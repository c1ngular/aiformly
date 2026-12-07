package api

import (
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/c1ngular/aiformly/internal/license"
)

// LicenseHandler 授权状态查询与续期上传。
// Get 登录即可（前端横幅/卡片数据源）；Upload 运营管理员及以上（路由层 RBAC），
// 且在只读模式下经 license.WriteExempt 放行——续期通道永不被锁。
type LicenseHandler struct {
	mgr *license.Manager
}

// NewLicense 创建授权处理器。
func NewLicense(mgr *license.Manager) *LicenseHandler {
	return &LicenseHandler{mgr: mgr}
}

// licenseStatus 状态查询响应体。
type licenseStatus struct {
	State      string     `json:"state"`                 // disabled/valid/grace/expired
	Licensee   string     `json:"licensee,omitempty"`    // 被授权方
	Tier       string     `json:"tier,omitempty"`        // 档位
	Seats      int        `json:"seats,omitempty"`       // 0 = 不限（omitted 同义）
	LicenseID  string     `json:"license_id,omitempty"`  // 授权编号
	Expires    *time.Time `json:"expires,omitempty"`     // 到期时间
	DaysLeft   *int       `json:"days_left,omitempty"`   // 剩余天数（已过期为负）
	GraceUntil *time.Time `json:"grace_until,omitempty"` // 宽限期截止（grace 态返回）
	WarnDays   int        `json:"warn_days"`             // 到期前提醒窗口（前端计算琥珀横幅起点）
}

// status 组装当前状态响应。Snapshot 一次取回状态与 claims，避免代际错配。
func (h *LicenseHandler) status() licenseStatus {
	state, claims := h.mgr.Snapshot()
	st := licenseStatus{State: string(state), WarnDays: license.WarnBeforeDays}
	if claims == nil {
		return st
	}
	st.Licensee = claims.Licensee
	st.Tier = claims.Tier
	st.Seats = claims.Seats
	st.LicenseID = claims.ID
	expires := claims.Expires
	st.Expires = &expires
	days := int(math.Ceil(time.Until(expires).Hours() / 24))
	st.DaysLeft = &days
	if st.State == string(license.StateGrace) {
		grace := expires.Add(license.GracePeriod)
		st.GraceUntil = &grace
	}
	return st
}

// Get 授权状态（登录即可：全体用户的横幅需要 state；敏感度低——仅授权元数据）。
func (h *LicenseHandler) Get(w http.ResponseWriter, r *http.Request) {
	JSON(w, http.StatusOK, h.status())
}

// Upload 上传新授权文件（运营管理员及以上）：验签 → 写入 license.file 路径 → Reload。
// 全程不重启；失败时旧授权保持不变（坏文件永不导致停机/降级）。
func (h *LicenseHandler) Upload(w http.ResponseWriter, r *http.Request) {
	path := h.mgr.Path()
	if path == "" {
		Error(w, http.StatusBadRequest, "license.file 未配置，无法上传授权")
		return
	}
	if err := r.ParseMultipartForm(1 << 20); err != nil { // license 文件极小，1MiB 封顶
		Error(w, http.StatusBadRequest, "请求格式错误（multipart 表单，字段名 file）")
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		Error(w, http.StatusBadRequest, "缺少授权文件（multipart 字段 file）")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 1<<20+1))
	if err != nil || len(data) == 0 {
		Error(w, http.StatusBadRequest, "授权文件读取失败或为空")
		return
	}
	if len(data) > 1<<20 {
		Error(w, http.StatusBadRequest, "授权文件过大（上限 1MiB），请确认文件来自签发方")
		return
	}

	if _, err := h.mgr.Verify(data); err != nil {
		switch {
		case errors.Is(err, license.ErrBadSignature):
			Error(w, http.StatusBadRequest, "签名验证失败：文件可能被篡改或与本系统授权密钥不匹配")
		case errors.Is(err, license.ErrMissingExpiry):
			Error(w, http.StatusBadRequest, "授权文件缺少到期时间（expires）")
		case errors.Is(err, license.ErrMalformed):
			Error(w, http.StatusBadRequest, "授权文件格式无效，请使用签发方提供的 license.json")
		default:
			Error(w, http.StatusBadRequest, "授权文件无效")
		}
		return
	}

	// 原子落盘（临时文件 + rename）：杜绝半写文件让下次启动撞上 fail-fast
	// 验签而拒绝启动；CreateTemp 默认 0600，经 rename 继承到正式路径
	tmp, err := os.CreateTemp(filepath.Dir(path), ".license-*")
	if err != nil {
		Error(w, http.StatusInternalServerError, "授权文件写入失败")
		return
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }() // rename 成功后删除报 ENOENT，忽略
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		Error(w, http.StatusInternalServerError, "授权文件写入失败")
		return
	}
	if err := tmp.Close(); err != nil {
		Error(w, http.StatusInternalServerError, "授权文件写入失败")
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		Error(w, http.StatusInternalServerError, "授权文件写入失败")
		return
	}
	if err := h.mgr.Reload(); err != nil {
		// 验签已通过，落盘后重读失败属异常环境问题；状态未切换
		Error(w, http.StatusInternalServerError, "授权文件已写入但加载失败，请检查文件权限")
		return
	}
	JSON(w, http.StatusOK, h.status())
}
