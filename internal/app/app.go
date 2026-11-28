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
	"github.com/c1ngular/aiformly/internal/version"
	"github.com/c1ngular/aiformly/migrations"
)

// Run 启动服务并阻塞，收到 SIGINT/SIGTERM 后优雅退出。
func Run(cfg *config.Config) error {
	handle, err := db.Open(cfg.Database)
	if err != nil {
		return err
	}
	defer handle.Close()

	if err := db.Migrate(handle, migrations.FS); err != nil {
		return fmt.Errorf("执行数据库迁移: %w", err)
	}
	db.PostMigrate(handle)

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

	handler := newRouter(cfg, handle)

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
func backupLoop(ctx context.Context, handle *sql.DB, cfg config.BackupConfig) {
	interval := cfg.Interval
	if interval <= 0 {
		interval = backupInterval
	}
	if err := db.TryRunBackup(handle, cfg); err != nil && !errors.Is(err, db.ErrBackupInProgress) {
		log.Printf("数据库备份失败: %v", err)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := db.TryRunBackup(handle, cfg); err != nil && !errors.Is(err, db.ErrBackupInProgress) {
				log.Printf("数据库备份失败: %v", err)
			}
		}
	}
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
