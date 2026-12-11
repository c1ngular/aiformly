// 数据库备份：基于 SQLite VACUUM INTO 的在线快照，
// 可选 AES-256-GCM 加密（对应 app.yaml backup 段），并按保留期清理。
package db

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/migrations"
)

// backupPrefix 备份文件名前缀，保留期清理只处理该前缀的产物。
const backupPrefix = "backup-"

// BackupDefaultRetentionDays 保留天数未配置时的内置默认（app.yaml 与
// 运行设置均未覆盖时生效）。
const BackupDefaultRetentionDays = 30

// ErrBackupInProgress 已有一个备份正在执行（防并发）。
var ErrBackupInProgress = errors.New("已有备份正在执行，请稍后再试")

// backupNameRE 合法备份文件名：backup-<时间戳>.db 或 .db.enc。
// 下载/恢复接口据此拒绝任意路径（防目录穿越）。
var backupNameRE = regexp.MustCompile(`^backup-\d{8}T\d{6}(-[a-z0-9-]+)?\.db(\.enc)?$`)

// ValidBackupName 校验备份文件名是否合法（仅允许本包生成的产物名）。
func ValidBackupName(name string) bool {
	return backupNameRE.MatchString(name)
}

// backupRunning 手动/定时备份共用的互斥标记。
var backupRunning atomic.Bool

// TryRunBackup 带防并发的备份入口：已有备份在执行时返回 ErrBackupInProgress。
// 手动备份 API 与定时备份循环统一走这里。
func TryRunBackup(handle *sql.DB, cfg config.BackupConfig) error {
	if !backupRunning.CompareAndSwap(false, true) {
		return ErrBackupInProgress
	}
	defer backupRunning.Store(false)
	return RunBackup(handle, cfg)
}

// BackupInfo 备份文件信息（系统管理-备份列表用）。
type BackupInfo struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"size_bytes"`
	Mtime     string `json:"mtime"`
	Encrypted bool   `json:"encrypted"`
}

// ListBackups 列出备份目录下的备份产物（backup-*.db / .db.enc）。
// 目录不存在或不可读时返回空列表与错误信息（调用方决定如何提示）。
func ListBackups(cfg config.BackupConfig) ([]BackupInfo, error) {
	entries, err := os.ReadDir(cfg.Directory)
	if err != nil {
		return nil, err
	}
	list := []BackupInfo{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !isBackupFile(name) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		list = append(list, BackupInfo{
			Name:      name,
			SizeBytes: info.Size(),
			Mtime:     info.ModTime().UTC().Format("2006-01-02 15:04:05"),
			Encrypted: strings.HasSuffix(name, ".enc"),
		})
	}
	return list, nil
}

// RestoreBackup 用指定备份文件恢复主库：
//  1. 加密备份先解密校验（密钥不匹配/文件损坏即失败，此时主库与备份
//     目录均未改动，不产生任何残留）；随后只读打开做严格可用性校验
//     （见 verifySQLiteFile）；
//  2. 再对当前库做一次安全备份（backup-<ts>-pre-restore.db）；
//  3. 把备份复制到主库同目录的唯一临时文件（失败时主库与连接池均未改动）；
//  4. **关闭 handle** 后以 rename 原子替换主库文件，rename 成功才清除
//     WAL/SHM 残留（顺序颠倒会在 rename 失败时丢掉未 checkpoint 的已提交事务）。
//
// 为什么必须先关闭 handle：只替换磁盘文件时，运行中的服务仍持有旧文件
// 句柄，此后全部写入都落到已被 unlink 的旧 inode 上——接口照常返回 200，
// 数据却永久丢失。关闭连接池后一切数据库访问立即失败（fail-closed），
// 调用方必须提示管理员立即重启服务。
func RestoreBackup(handle *sql.DB, cfg config.BackupConfig, dbPath, name string) (safetyBackup string, err error) {
	if !ValidBackupName(name) {
		return "", fmt.Errorf("备份文件名不合法: %s", name)
	}
	src := filepath.Join(cfg.Directory, name)
	if _, err := os.Stat(src); err != nil {
		return "", fmt.Errorf("备份文件不存在: %s", name)
	}
	if dbPath == "" {
		return "", errors.New("未配置主库路径（database.path）")
	}

	// 1. 先校验备份可用（.enc 解密到临时文件，密钥不匹配在此失败）：
	//    必须先于安全备份执行，否则密钥错误的恢复尝试每次都会留下
	//    一个无用的 *-pre-restore.db 残留。
	plainPath := src
	if strings.HasSuffix(name, ".enc") {
		plain, err := decryptFile(src, cfg.EncryptionKeyFile)
		if err != nil {
			return "", fmt.Errorf("解密备份失败: %w", err)
		}
		tmp, err := os.CreateTemp(cfg.Directory, "restore-*.db")
		if err != nil {
			return "", fmt.Errorf("创建临时文件: %w", err)
		}
		defer func() {
			tmp.Close()
			os.Remove(tmp.Name())
		}()
		if _, err := tmp.Write(plain); err != nil {
			return "", fmt.Errorf("写入临时文件: %w", err)
		}
		if err := tmp.Close(); err != nil {
			return "", err
		}
		plainPath = tmp.Name()
		defer os.Remove(plainPath)
	}
	// 1b. 再做严格可用性校验：损坏/外键不一致/来自更新版本/空实例的备份
	//     一旦覆盖主库，就只剩 *-pre-restore.db 可回退，宁可在此失败也不动主库。
	if err := verifySQLiteFile(plainPath); err != nil {
		return "", fmt.Errorf("备份文件不可用（拒绝覆盖主库）: %w", err)
	}

	// 2. 备份校验通过后，再对当前库做安全备份（VACUUM INTO 要求目标
	//    不存在；同秒撞名时生成唯一名而非删除旧安全备份）。
	safetyPath := uniqueBackupTarget(cfg.Directory,
		backupPrefix+time.Now().Format("20060102T150405")+"-pre-restore")
	safetyBackup = filepath.Base(safetyPath)
	if _, err := handle.Exec("VACUUM INTO ?", safetyPath); err != nil {
		// 清理可能残留的半成品，失败路径不留残留
		_ = os.Remove(safetyPath)
		return "", fmt.Errorf("恢复前安全备份失败: %w", err)
	}

	// 3. 复制到同目录唯一临时文件（避免跨设备 rename 失败）。
	//    临时名用 O_EXCL 创建，固定名会让两个并发恢复互相覆盖。
	//    复制放在关闭连接池之前：复制失败时服务仍可继续正常服务。
	tmpFile, err := os.CreateTemp(filepath.Dir(dbPath), filepath.Base(dbPath)+".restore-*.tmp")
	if err != nil {
		return "", fmt.Errorf("创建恢复临时文件: %w", err)
	}
	tmpTarget := tmpFile.Name()
	if err := tmpFile.Close(); err != nil {
		os.Remove(tmpTarget)
		return "", fmt.Errorf("创建恢复临时文件: %w", err)
	}
	if err := copyFile(plainPath, tmpTarget); err != nil {
		os.Remove(tmpTarget)
		return "", fmt.Errorf("复制恢复文件: %w", err)
	}

	// 4. 关闭连接池后再替换文件：仍有连接持有旧 inode 时替换，会让此后
	//    的写入静默丢失（见函数说明）。关闭后服务不可用，属预期行为。
	if err := handle.Close(); err != nil {
		os.Remove(tmpTarget)
		return "", fmt.Errorf("关闭数据库连接池失败（拒绝在仍有连接时替换主库文件）: %w", err)
	}
	// 顺序不可颠倒：必须先 rename 再清 WAL/SHM。若先删 WAL 而 rename 失败
	// （权限/只读文件系统等），主库文件仍在但未 checkpoint 的已提交事务已永久丢失。
	if err := os.Rename(tmpTarget, dbPath); err != nil {
		os.Remove(tmpTarget)
		return "", fmt.Errorf("替换主库文件失败（连接池已关闭，服务必须重启）: %w", err)
	}
	// 主库已替换，旧 WAL/SHM 必须清掉，否则会被应用到新库上。
	// 此处已无退路（主库已被覆盖），失败只能显式上报，交由人工处理。
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(dbPath + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return safetyBackup, fmt.Errorf("主库已替换为备份 %s，但清除 %s%s 失败（旧 WAL 可能被应用到新库，请人工处理；安全备份: %s）: %w",
				name, dbPath, suffix, safetyBackup, err)
		}
	}
	log.Printf("数据库已从备份 %s 恢复（安全备份: %s），连接池已关闭，需重启服务", name, safetyBackup)
	return safetyBackup, nil
}

// verifySQLiteFile 只读打开备份文件并做严格可用性校验，全部通过才允许
// 覆盖主库（任一不满足即拒绝，此时主库与备份目录均未改动）：
//  1. integrity_check 必须恰好返回一行 "ok"；
//  2. foreign_key_check 必须没有任何违规行；
//  3. schema_migrations 必须存在且非空，且每条版本都在当前二进制内嵌的
//     迁移集合内（备份来自更新的版本时，旧二进制无法安全承载其 schema）；
//  4. users / registry_types 必须非空——空实例或未初始化的快照一旦覆盖
//     主库，等于静默清空全部业务数据。
//
// 只读打开不会创建/修改目标文件，也不会触碰主库。
func verifySQLiteFile(path string) error {
	handle, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=query_only(1)")
	if err != nil {
		return fmt.Errorf("打开 %s: %w", path, err)
	}
	defer handle.Close()

	// 1. 页级完整性
	integrity, err := queryStrings(handle, `PRAGMA integrity_check`)
	if err != nil {
		return fmt.Errorf("integrity_check: %w", err)
	}
	if len(integrity) != 1 || integrity[0] != "ok" {
		return fmt.Errorf("integrity_check 未通过: %v", integrity)
	}

	// 2. 外键一致性（与是否启用外键约束无关，只报告数据层的不一致）
	fkViolations, err := countRows(handle, `PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("foreign_key_check: %w", err)
	}
	if fkViolations > 0 {
		return fmt.Errorf("foreign_key_check 发现 %d 处外键不一致", fkViolations)
	}

	// 3. 迁移版本
	embedded, err := embeddedMigrationVersions()
	if err != nil {
		return err
	}
	versions, err := queryStrings(handle, `SELECT version FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("读取备份的迁移版本（schema_migrations 缺失或不可读）: %w", err)
	}
	if len(versions) == 0 {
		return errors.New("备份没有任何迁移记录（schema_migrations 为空），不是有效的应用快照")
	}
	for _, v := range versions {
		if !embedded[v] {
			return fmt.Errorf("备份含当前二进制未内嵌的迁移 %s（备份来自更新的版本），请先用匹配的二进制再恢复", v)
		}
	}

	// 4. 关键表非空
	for _, table := range []string{"users", "registry_types"} {
		var n int
		if err := handle.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			return fmt.Errorf("读取 %s 行数: %w", table, err)
		}
		if n == 0 {
			return fmt.Errorf("%s 表为空（疑似空实例或未初始化的快照），拒绝覆盖主库", table)
		}
	}
	return nil
}

// queryStrings 执行查询并把首列收集为字符串切片（校验用的只读辅助）。
func queryStrings(handle *sql.DB, query string, args ...any) ([]string, error) {
	rows, err := handle.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// countRows 执行查询并只统计返回行数（列数/类型不关心的诊断查询用）。
func countRows(handle *sql.DB, query string, args ...any) (int, error) {
	rows, err := handle.Query(query, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		n++
	}
	return n, rows.Err()
}

// embeddedMigrationVersions 当前二进制内嵌的迁移版本集合（文件名去 .sql）。
func embeddedMigrationVersions() (map[string]bool, error) {
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		return nil, fmt.Errorf("读取内嵌迁移目录: %w", err)
	}
	out := make(map[string]bool, len(entries))
	for _, e := range entries {
		name := e.Name()
		if !migrationNameRE.MatchString(name) {
			continue
		}
		out[strings.TrimSuffix(name, ".sql")] = true
	}
	return out, nil
}

// copyFile 按块复制文件内容并保留 0600 权限。
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}

// uniqueBackupTarget 生成备份目标路径（stem 形如 backup-<时间戳>[标识]）。
// VACUUM INTO 要求目标不存在，而时间戳只精确到秒——同秒内再次备份会撞名，
// 此前直接 os.Remove 先删旧产物会导致快照被静默覆盖。改为目标已存在时
// 附加短随机 hex 后缀生成唯一名（仍满足 backupNameRE），绝不删除旧产物；
// 随机源异常时退回原名，由 VACUUM INTO 的"目标已存在"报错兜底（宁可
// 失败也不覆盖）。
func uniqueBackupTarget(dir, stem string) string {
	target := filepath.Join(dir, stem+".db")
	if _, err := os.Stat(target); err != nil {
		return target
	}
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return target
	}
	return filepath.Join(dir, fmt.Sprintf("%s-%s.db", stem, hex.EncodeToString(buf)))
}

// RunBackup 执行一次数据库备份；cfg.Enabled 为 false 时直接返回。
// 产物为 directory/backup-<时间戳>.db，启用加密时为 .db.enc（nonce||密文）。
// 完成后按 retention_days（缺省 30 天）清理过期备份。
func RunBackup(handle *sql.DB, cfg config.BackupConfig) error {
	return runBackup(handle, cfg, false)
}

// RunSnapshot 强制执行一次备份快照，忽略 cfg.Enabled：升级/回滚前的快照是
// 数据库回退的唯一手段，不能被「日常备份关闭」的配置静默跳过（部署脚本曾
// 因此在 backup.enabled=false 的站点上拿到「快照完成」却没有任何产物）。
func RunSnapshot(handle *sql.DB, cfg config.BackupConfig) error {
	return runBackup(handle, cfg, true)
}

func runBackup(handle *sql.DB, cfg config.BackupConfig, force bool) error {
	if !cfg.Enabled && !force {
		return nil
	}
	if err := os.MkdirAll(cfg.Directory, 0o700); err != nil {
		return fmt.Errorf("创建备份目录: %w", err)
	}

	// 同秒撞名时生成唯一名，不删除旧快照（防静默覆盖）
	target := uniqueBackupTarget(cfg.Directory, backupPrefix+time.Now().Format("20060102T150405"))
	if _, err := handle.Exec("VACUUM INTO ?", target); err != nil {
		return fmt.Errorf("在线备份(VACUUM INTO): %w", err)
	}

	if cfg.Encrypt {
		if err := encryptFile(target, cfg.EncryptionKeyFile); err != nil {
			_ = os.Remove(target)
			return err
		}
		log.Printf("数据库备份完成(已加密): %s.enc", target)
	} else {
		log.Printf("数据库备份完成: %s", target)
	}

	cleanExpired(cfg)
	return nil
}

// cleanExpired 删除超过保留期的 backup-*.db / .db.enc 产物。
func cleanExpired(cfg config.BackupConfig) {
	retention := cfg.RetentionDays
	if retention <= 0 {
		retention = BackupDefaultRetentionDays
	}
	cutoff := time.Now().AddDate(0, 0, -retention)

	entries, err := os.ReadDir(cfg.Directory)
	if err != nil {
		log.Printf("读取备份目录失败: %v", err)
		return
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !isBackupFile(name) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(cfg.Directory, name)); err != nil {
			log.Printf("删除过期备份 %s 失败: %v", name, err)
		} else {
			log.Printf("已清理过期备份: %s", name)
		}
	}
}

func isBackupFile(name string) bool {
	return strings.HasPrefix(name, backupPrefix) &&
		(strings.HasSuffix(name, ".db") || strings.HasSuffix(name, ".db.enc"))
}

// encryptFile 用 keyFile 中的密钥以 AES-256-GCM 加密文件，
// 输出 <path>.enc（12 字节 nonce||密文）并删除明文。
//
// 密钥文件缺失即失败（fail-closed）：运行时自动生成新密钥会让此前全部
// 历史加密备份永久不可解密，且事故在备份"成功"时才显形。密钥必须由
// 部署/引导流程显式供给并做异地托管（docs/deploy_design.md §9.1）。
func encryptFile(path, keyFile string) error {
	key, err := loadKey(keyFile)
	if err != nil {
		return fmt.Errorf("备份加密密钥不可用（拒绝自动生成新密钥：历史加密备份将永久无法解密）: %w", err)
	}
	plaintext, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读取待加密备份: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return fmt.Errorf("初始化 AES: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return fmt.Errorf("初始化 GCM: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return fmt.Errorf("生成 nonce: %w", err)
	}
	out := gcm.Seal(nonce, nonce, plaintext, nil)
	if err := os.WriteFile(path+".enc", out, 0o600); err != nil {
		return fmt.Errorf("写入加密备份: %w", err)
	}
	return os.Remove(path)
}

// decryptFile 为恢复/校验流程解密 .enc 备份（nonce||密文格式）。
func decryptFile(path, keyFile string) ([]byte, error) {
	key, err := loadKey(keyFile)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取加密备份: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("初始化 AES: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("初始化 GCM: %w", err)
	}
	if len(data) < gcm.NonceSize() {
		return nil, errors.New("加密备份文件损坏（长度不足）")
	}
	plain, err := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], nil)
	if err != nil {
		return nil, fmt.Errorf("解密备份（密钥不匹配或文件损坏）: %w", err)
	}
	return plain, nil
}

// loadKey 只读取密钥，不生成：密钥缺失一律报错（加密与解密路径都必须
// 使用运维显式供给的同一把密钥）。
func loadKey(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取密钥文件 %s: %w", path, err)
	}
	return parseKey(data)
}

// parseKey 接受 64 位 hex 字符串或 32 字节原始密钥。
func parseKey(data []byte) ([]byte, error) {
	s := strings.TrimSpace(string(data))
	if len(s) == 64 {
		if key, err := hex.DecodeString(s); err == nil {
			return key, nil
		}
	}
	if len(s) == 32 {
		return []byte(s), nil
	}
	return nil, fmt.Errorf("密钥文件格式错误（应为 64 位 hex 或 32 字节原始密钥）")
}
