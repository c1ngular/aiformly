// 本地开发调试入口：8443 端口 + 关闭 TLS/重定向，配合 frontend 的 Vite proxy 使用。
// 数据库固定用 /tmp/aiformly_dev.db，与生产 app.yaml 的路径隔离。
package main

import (
	"github.com/c1ngular/aiformly/internal/app"
	"github.com/c1ngular/aiformly/internal/config"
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
	// 会话 Cookie 的 Secure 标志随 TLS 一起关闭：明文 HTTP 下非 localhost 源
	// （局域网 IP 访问 Vite dev server 联调）浏览器会拒收 Secure Cookie，
	// 表现为登录 200 后仍全部 401；localhost 豁免掩盖了该问题
	cfg.Security.Session.CookieSecure = false
	cfg.Database.Path = "/tmp/aiformly_dev.db"
	// 开发环境可写目录，避免生产路径（/var/backups、/var/lib）权限问题
	cfg.Backup.Directory = "/tmp/aiformly_dev_backups"
	cfg.Backup.Encrypt = false // 加密密钥文件在生产 /etc/aiformly/keys，开发环境不加密
	// 引导密码文件指向容器内路径（/etc/aiformly/keys），开发机不存在：dev 清库引导时
	// 沿用随机生成初始密码（打印在启动日志），与容器 keys 卷解耦
	cfg.Bootstrap.Admin.PasswordFile = ""
	// dev 不启用授权校验（license.file 留空即 disabled）；需要调试授权链路时
	// 用 cmd/licensegen + 测试 key 签发后显式指向临时文件
	cfg.License.File = ""
	cfg.Security.Upload.Dir = "/tmp/aiformly_dev_uploads"

	if err := app.Run(cfg); err != nil {
		panic(err)
	}
}
