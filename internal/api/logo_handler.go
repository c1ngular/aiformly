// Logo 每部署品牌 Logo 端点。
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

// Logo 品牌 Logo：GET /logo 返回 app.yaml app.logo_file 指向的部署自有 Logo。
// 公开无认证（登录页与侧边栏头部需要；图片无敏感信息）。仅在配置了
// logo_file 时由路由接管（见 routes.go）；文件缺失/不可读时回退内嵌缺省
// 图标（fail-open，装饰性配置不阻断启动），与 favicon/theme.css 同策略。
//
// 与 favicon 不同：格式不限（svg/png/jpg/webp/gif，宽高比不限），路由名
// /logo 不含扩展名，Content-Type 由文件实际扩展名推断（未识别扩展名回退
// 内容嗅探，再回退 SVG——路由语义最常见的品牌图格式）。
type Logo struct {
	cfg *config.Config
}

// NewLogo 构造品牌 Logo 端点。
func NewLogo(cfg *config.Config) *Logo {
	return &Logo{cfg: cfg}
}

// Serve 处理 GET /logo。
func (h *Logo) Serve(w http.ResponseWriter, r *http.Request) {
	// no-cache：换 Logo 后普通刷新即生效，避免「改了配置浏览器仍拿旧图」
	w.Header().Set("Cache-Control", "no-cache")

	data, err := os.ReadFile(h.cfg.App.LogoFile)
	if err == nil {
		ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(h.cfg.App.LogoFile)))
		if ct == "" {
			ct = http.DetectContentType(data)
		}
		w.Header().Set("Content-Type", ct)
		_, _ = w.Write(data)
		return
	}

	// 配置指向的 Logo 不可读：回退内嵌缺省图标，仅告警不阻断
	log.Printf("logo_file 读取失败（回退内嵌缺省图标）: %v", err)
	f, err := frontend.FS.Open("dist/favicon.svg")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "image/svg+xml")
	_, _ = io.Copy(w, f)
}
