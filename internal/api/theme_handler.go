// Theme 界面主题预设端点。
package api

import (
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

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

	css := bumpSelectorSpecificity(data)

	// ETag = 改写后内容 sha256 前 16 位十六进制
	sum := sha256.Sum256(css)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(css)
}

// bumpSelectorSpecificity 主题选择器特异性升档：`:root` → `html:root:root`。
//
// 官方导出以 `:root` / `:root[theme-mode=...]`（0,1,0 / 0,2,0）声明 token，与
// tdesign.min.css 内置默认值（`:root[theme-mode='light']` 等，0,2,0）同优先级，
// 胜负完全取决于加载顺序——而 index.html 中 Vite 打包的组件库样式排在
// /theme.css 之后，同优先级下默认蓝永远覆盖主题（官方「import 该 CSS」方案
// 正是靠 bundle 内 import 顺序规避此问题）。
//
// 升档后 `html:root:root`（0,2,1）及其变体（0,3,1）恒高于内置默认，
// 无论加载顺序如何主题必胜，且文件保持生成器原样入库、改写仅发生在服务时。
// 一次性全量替换安全：`:root` 仅出现在两个选择器块，不会命中 token 值。
func bumpSelectorSpecificity(css []byte) []byte {
	return []byte(strings.ReplaceAll(string(css), ":root", "html:root:root"))
}
