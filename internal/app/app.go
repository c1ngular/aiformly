// Package app 负责服务端启动装配：配置 → 数据库 → 迁移 → 引导 → HTTP 服务 → 优雅退出。
package app

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/c1ngular/aiformly/internal/auth"
	"github.com/c1ngular/aiformly/internal/bootstrap"
	"github.com/c1ngular/aiformly/internal/config"
	"github.com/c1ngular/aiformly/internal/db"
	"github.com/c1ngular/aiformly/internal/license"
	"github.com/c1ngular/aiformly/internal/permissions"
	"github.com/c1ngular/aiformly/internal/search"
	"github.com/c1ngular/aiformly/internal/settings"
	"github.com/c1ngular/aiformly/internal/version"
	"github.com/c1ngular/aiformly/migrations"
)

// Run 启动服务并阻塞，收到 SIGINT/SIGTERM 后优雅退出。
func Run(cfg *config.Config) error {
	if !cfg.Authorization.Enabled {
		log.Printf("!! 授权校验已关闭（authorization.enabled=false）：权限矩阵校验全部跳过，仅可用于本地开发/演练")
	}
	handle, err := db.Open(cfg.Database)
	if err != nil {
		return err
	}
	defer handle.Close()

	// 授权：未配置 license.file 即 disabled；配置了路径但验签失败/文件损坏
	// fail-fast 拒绝启动（防篡改语义）；文件缺失则照常启动并进入只读
	licMgr, err := newLicenseManager(cfg)
	if err != nil {
		return err
	}
	if licMgr.Path() != "" {
		log.Printf("授权状态: %s", licMgr.State())
	}

	if err := db.Migrate(handle, migrations.FS); err != nil {
		return fmt.Errorf("执行数据库迁移: %w", err)
	}
	db.PostMigrate(handle)

	// 全局搜索索引幂等回填（迁移后首次启动/意外漂移时全量重建；
	// fail-open 不阻断启动，docs/search_design.md §8）
	if n, err := search.BackfillIfNeeded(handle); err != nil {
		log.Printf("搜索索引回填失败（可经维护页重建）: %v", err)
	} else if n > 0 {
		log.Printf("搜索索引已回填 %d 条记录", n)
	}

	// 权限矩阵：迁移已建表与种子，加载失败即数据异常，fail-fast 拒绝启动
	permMgr, err := permissions.NewManager(handle)
	if err != nil {
		return fmt.Errorf("加载权限矩阵: %w", err)
	}

	created, initialPassword, err := bootstrap.Run(handle, cfg)
	if err != nil {
		return fmt.Errorf("执行启动引导: %w", err)
	}
	if created {
		if initialPassword != "" {
			fmt.Printf(`
========================================
 首次启动引导完成
 内置管理员账号: %s
 初始密码: %s
 请立即登录并修改密码！
========================================
`, cfg.Bootstrap.Admin.Username, initialPassword)
		} else {
			fmt.Printf(`
========================================
 首次启动引导完成
 内置管理员账号: %s
 初始密码来自 bootstrap 配置（不回显），请直接登录使用
========================================
`, cfg.Bootstrap.Admin.Username)
		}
	}

	// 后台定期清理过期会话
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go cleanupLoop(ctx, handle)

	// 后台定期备份数据库（app.yaml backup 段）
	if cfg.Backup.Enabled {
		go backupLoop(ctx, handle, cfg.Backup)
	}

	// 后台定期复查授权文件：续期文件落盘后免重启生效
	if licMgr.Path() != "" {
		go licenseLoop(ctx, licMgr)
	}

	handler, _ := newRouter(cfg, handle, licMgr, permMgr)

	srv := &http.Server{
		Addr:              net.JoinHostPort(cfg.Server.Host, strconv.Itoa(cfg.Server.Port)),
		Handler:           handler,
		ReadTimeout:       cfg.Server.ReadTimeout,
		ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout,
		WriteTimeout:      cfg.Server.WriteTimeout,
		IdleTimeout:       cfg.Server.IdleTimeout,
		MaxHeaderBytes:    cfg.Server.MaxHeaderBytes,
	}
	if cfg.TLS.Enabled {
		srv.TLSConfig = &tls.Config{MinVersion: parseTLSVersion(cfg.TLS.MinVersion)}
	}

	if cfg.HTTPRedirect.Enabled {
		go runRedirectServer(cfg)
	}

	serveErr := make(chan error, 1)
	go func() {
		ln, err := net.Listen("tcp", srv.Addr)
		if err != nil {
			serveErr <- err
			return
		}
		log.Printf("AIFormly %s 监听 %s（TLS=%v）", version.Current(), srv.Addr, cfg.TLS.Enabled)
		if cfg.TLS.Enabled {
			serveErr <- srv.ServeTLS(ln, cfg.TLS.CertFile, cfg.TLS.KeyFile)
		} else {
			serveErr <- srv.Serve(ln)
		}
	}()

	select {
	case <-ctx.Done():
		log.Println("收到退出信号，正在优雅关闭……")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("关闭服务: %w", err)
		}
		return nil
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// newLicenseManager 装配授权管理器：未配置路径即 disabled；
// 配置了路径则加载并验签——内容非法/验签失败返回错误（启动 fail-fast），
// 文件缺失返回 nil 错误（照常启动，State 为 expired 进入只读）。
func newLicenseManager(cfg *config.Config) (*license.Manager, error) {
	if cfg.License.File == "" {
		return license.NewManager(nil, "", nil), nil
	}
	pub, err := license.EmbeddedPublicKey()
	if err != nil {
		return nil, fmt.Errorf("解析内嵌授权公钥: %w", err)
	}
	mgr := license.NewManager(pub, cfg.License.File, nil)
	if err := mgr.Reload(); err != nil {
		return nil, fmt.Errorf("授权文件无效（拒绝启动，防篡改语义）: %w", err)
	}
	return mgr, nil
}

// licenseLoop 按固定间隔复查授权文件：续期落盘免重启生效；
// 验签失败仅告警并保留上次有效授权（不因坏文件降级），状态变更打印日志。
func licenseLoop(ctx context.Context, mgr *license.Manager) {
	ticker := time.NewTicker(license.RecheckInterval)
	defer ticker.Stop()
	last := mgr.State()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := mgr.Reload(); err != nil {
				log.Printf("授权复查失败（保留上次有效授权）: %v", err)
			}
			if s := mgr.State(); s != last {
				log.Printf("授权状态变更: %s → %s", last, s)
				last = s
			}
		}
	}
}

func cleanupLoop(ctx context.Context, handle *sql.DB) {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := auth.CleanupSessions(handle); err != nil {
				log.Printf("清理过期会话失败: %v", err)
			}
		}
	}
}

// backupInterval 默认自动备份间隔，可由 backup.interval 覆盖。
const backupInterval = 24 * time.Hour

// backupLoop 启动时立即备份一次，之后按间隔周期备份。
// 间隔与保留天数每次触发时从运行设置在线读取（改动无需重启，
// 间隔变化即刻重置计时器），未设置时回落 yaml 配置。
func backupLoop(ctx context.Context, handle *sql.DB, cfg config.BackupConfig) {
	base := cfg.Interval
	if base <= 0 {
		base = backupInterval
	}
	interval := settings.BackupInterval(handle, base)
	if err := db.TryRunBackup(handle, effectiveBackupCfg(handle, cfg)); err != nil && !errors.Is(err, db.ErrBackupInProgress) {
		log.Printf("数据库备份失败: %v", err)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if next := settings.BackupInterval(handle, base); next != interval {
				interval = next
				ticker.Reset(interval)
			}
			if err := db.TryRunBackup(handle, effectiveBackupCfg(handle, cfg)); err != nil && !errors.Is(err, db.ErrBackupInProgress) {
				log.Printf("数据库备份失败: %v", err)
			}
		}
	}
}

// effectiveBackupCfg 返回叠加运行设置后的备份配置（当前仅保留天数）。
func effectiveBackupCfg(handle *sql.DB, cfg config.BackupConfig) config.BackupConfig {
	cfg.RetentionDays = settings.BackupRetentionDays(handle, cfg.RetentionDays)
	return cfg
}

// runRedirectServer 把 HTTP 请求 308 重定向到 HTTPS。
// 跳转目标按请求 Host 计算（兼容反代/多主机名），缺失时回退配置地址；
// 端口始终取 TLS 监听端口（HTTP 端口可能非默认值）。
func runRedirectServer(cfg *config.Config) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if host == "" {
			host = cfg.Server.Host
		}
		http.Redirect(w, r,
			"https://"+net.JoinHostPort(host, strconv.Itoa(cfg.Server.Port))+r.RequestURI,
			cfg.HTTPRedirect.StatusCode)
	})
	srv := &http.Server{
		Addr:              net.JoinHostPort(cfg.Server.Host, strconv.Itoa(cfg.HTTPRedirect.Port)),
		Handler:           handler,
		ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout,
	}
	log.Printf("HTTP 重定向服务监听 %s（跳转目标随请求 Host）", srv.Addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("HTTP 重定向服务退出: %v", err)
	}
}

func parseTLSVersion(s string) uint16 {
	switch s {
	case "TLS1.3":
		return tls.VersionTLS13
	default:
		return tls.VersionTLS12
	}
}
