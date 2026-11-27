package api

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"gitea.f.lijiang.cn/ushow/dutymgr/internal/config"
)

// Health 深度健康检查（公开无认证）：真实探测数据库可达性。
// 状态码即语义——200 可服务，503 数据库不可达。
// 供 Docker healthcheck、systemd、外部监视器轮询；无版本号
// （与「版本仅登录后可见」的安全决策一致）。
type Health struct {
	cfg    *config.Config
	handle *sql.DB
}

func NewHealth(cfg *config.Config, handle *sql.DB) *Health {
	return &Health{cfg: cfg, handle: handle}
}

// Health GET /api/health
func (h *Health) Health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	if err := h.handle.PingContext(ctx); err != nil {
		JSON(w, http.StatusServiceUnavailable, map[string]string{
			"status": "unavailable",
			"error":  "database unreachable",
		})
		return
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
