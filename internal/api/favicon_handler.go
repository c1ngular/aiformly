// Favicon 每部署品牌图标端点。
package api

import (
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/c1ngular/aiformly/frontend"
	"github.com/c1ngular/aiformly/internal/config"
)

// Favicon 品牌图标：GET /favicon.svg 返回 app.yaml app.favicon_file 指向的
// 部署自有图标。公开无认证（登录页与浏览器标签需要；图片无敏感信息）。
// 仅在配置了 favicon_file 时由路由接管（见 routes.go）；未配置时由 SPA
// 静态服务直接返回内嵌缺省图标。文件缺失/不可读时回退内嵌缺省（fail-open，
// 装饰性配置不阻断启动），与 theme.css 同策略。
type Favicon struct {
	cfg *config.Config
}

// NewFavicon 构造品牌图标端点。
func NewFavicon(cfg *config.Config) *Favicon {
	return &Favicon{cfg: cfg}
}

// Serve 处理 GET /favicon.svg。
func (h *Favicon) Serve(w http.ResponseWriter, r *http.Request) {
	// no-cache：换图标后普通刷新即生效，避免「改了配置浏览器仍拿旧图标」
	w.Header().Set("Cache-Control", "no-cache")

	data, err := os.ReadFile(h.cfg.App.FaviconFile)
	if err == nil {
		ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(h.cfg.App.FaviconFile)))
		if ct == "" {
			ct = "image/svg+xml" // 路由名即语义：非识别扩展名按 SVG 返回
		}
		w.Header().Set("Content-Type", ct)
		_, _ = w.Write(data)
		return
	}

	// 配置指向的图标不可读：回退内嵌缺省图标，仅告警不阻断
	log.Printf("favicon_file 读取失败（回退内嵌缺省图标）: %v", err)
	f, err := frontend.FS.Open("dist/favicon.svg")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "image/svg+xml")
	_, _ = io.Copy(w, f)
}
