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
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// backupPrefix 备份文件名前缀，保留期清理只处理该前缀的产物。
const backupPrefix = "backup-"

// RunBackup 执行一次数据库备份；cfg.Enabled 为 false 时直接返回。
// 产物为 directory/backup-<时间戳>.db，启用加密时为 .db.enc（nonce||密文）。
// 完成后按 retention_days（缺省 30 天）清理过期备份。
func RunBackup(handle *sql.DB, cfg config.BackupConfig) error {
	if !cfg.Enabled {
		return nil
	}
	if err := os.MkdirAll(cfg.Directory, 0o700); err != nil {
		return fmt.Errorf("创建备份目录: %w", err)
	}

	target := filepath.Join(cfg.Directory, backupPrefix+time.Now().Format("20060102T150405")+".db")
	// VACUUM INTO 要求目标文件不存在
	if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("清理旧备份目标: %w", err)
	}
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
		retention = 30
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
func encryptFile(path, keyFile string) error {
	key, err := loadOrCreateKey(keyFile)
	if err != nil {
		return err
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

// loadOrCreateKey 读取 32 字节密钥；文件不存在时生成随机密钥并以 hex 写入（0600）。
func loadOrCreateKey(path string) ([]byte, error) {
	if data, err := os.ReadFile(path); err == nil {
		return parseKey(data)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("读取密钥文件: %w", err)
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("生成密钥: %w", err)
	}
	if err := os.WriteFile(path, []byte(hex.EncodeToString(key)), 0o600); err != nil {
		return nil, fmt.Errorf("写入密钥文件 %s: %w", path, err)
	}
	log.Printf("已生成新的备份加密密钥: %s（请妥善保管，丢失后备份将无法恢复）", path)
	return key, nil
}

// loadKey 只读取密钥，不生成（解密路径必须用已有密钥）。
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
