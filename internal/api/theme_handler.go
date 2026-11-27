// Theme 界面主题预设端点。
package api

import (
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// Theme 界面主题预设：GET /theme.css 返回 app.yaml 选定的主题 CSS。
// 公开无认证（登录页同样需要主题；CSS 无敏感信息）。未配置或文件缺失时
// 返回空响应，浏览器回退 TDesign 内置默认主题（fail-open，装饰性配置
// 不阻断启动）。前端 index.html 以 <link> 静态引用，主题切换对前端
// JS 完全透明；深色/浅色模式由 <html theme-mode> 属性独立控制，两机制正交。
type Theme struct {
	cfg *config.Config
}

// NewTheme 构造主题端点。
func NewTheme(cfg *config.Config) *Theme {
	return &Theme{cfg: cfg}
}

// Serve 处理 GET /theme.css。
func (h *Theme) Serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	// no-cache：每次页面加载做轻量 ETag 再验证，换预设后普通刷新即生效，
	// 不产生「改了配置浏览器仍拿旧主题」的缓存陷阱
	w.Header().Set("Cache-Control", "no-cache")

	name := h.cfg.AppTheme()
	if name == "" {
		// 未配置主题：空响应 = TDesign 内置默认
		w.WriteHeader(http.StatusOK)
		return
	}

	data, err := os.ReadFile(filepath.Join(h.cfg.AppThemeDir(), name+".css"))
	if err != nil {
		// 主题文件缺失/不可读：回退内置默认，仅告警不阻断
		log.Printf("主题文件读取失败（回退内置默认）: %v", err)
		w.WriteHeader(http.StatusOK)
		return
	}

	// ETag = 内容 sha256 前 16 位十六进制
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(data)
}
