// 本地开发调试入口：8443 端口 + 关闭 TLS/重定向，配合 frontend 的 Vite proxy 使用。
// 数据库固定用 /tmp/dutymgr_dev.db，与生产 app.yaml 的路径隔离。
package main

import (
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/app"
	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

func main() {
	cfg, err := config.Load("config/app.yaml")
	if err != nil {
		panic(err)
	}
	cfg.Server.Port = 8443
	cfg.Server.Host = "127.0.0.1"
	cfg.TLS.Enabled = false
	cfg.HTTPRedirect.Enabled = false
	cfg.Database.Path = "/tmp/dutymgr_dev.db"
	// 开发环境可写目录，避免生产路径（/var/backups、/var/lib、/var/log）权限问题
	cfg.Backup.Directory = "/tmp/dutymgr_dev_backups"
	cfg.Backup.Encrypt = false // 加密密钥文件在生产 /etc/dutymgr/keys，开发环境不加密
	cfg.Audit.LogFile = "/tmp/dutymgr_dev_audit.log"
	cfg.Security.Upload.Dir = "/tmp/dutymgr_dev_uploads"

	if err := app.Run(cfg); err != nil {
		panic(err)
	}
}
