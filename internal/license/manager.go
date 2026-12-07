package license

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

// 策略常量：刻意不进 app.yaml（权益出自签名、策略出自代码，见 docs/license_design.md §6）。
const (
	// WarnBeforeDays 到期前 N 天开始提醒管理员（横幅/卡片）。
	WarnBeforeDays = 30
	// GracePeriod 过期后宽限期：期内仍可写，仅提醒；期满进入只读。
	GracePeriod = 14 * 24 * time.Hour
	// RecheckInterval 文件复查间隔：续期文件落盘后无需重启即生效。
	RecheckInterval = 24 * time.Hour
)

// State 授权状态。disabled 仅由"未配置 license.file"产生；
// 配置了路径但文件缺失/不可读按 expired 处理（防绕过，见设计 §4）。
type State string

const (
	StateDisabled State = "disabled" // 未启用授权校验（自有部署/dev 默认）
	StateValid    State = "valid"    // 签名有效且未到期
	StateGrace    State = "grace"    // 已过期但在宽限期内（可写 + 提醒）
	StateExpired  State = "expired"  // 超过宽限期 / 文件缺失（只读）
)

// writeExemptExact 只读模式下仍放行的写端点（防死锁，docs/license_design.md §4）：
//   - /api/license：续期通道——过期后必须仍能上传新授权，否则只能 SSH 恢复；
//   - /api/auth/logout：会话卫生操作。
//
// POST /api/auth/login 在公开路由（不走 authed 链），天然不受只读拦截。
var writeExemptExact = map[string]bool{
	"/api/auth/logout": true,
	"/api/license":     true,
}

// writeExemptPatterns 路径参数化的豁免端点，形状为 prefix + 单个路径段 + suffix。
//
// 目前只有 Excel 导出：它是 POST 但语义为只读，且只读态提示文案明确承诺
// 「可查看与导出数据」——授权过期正是客户最需要导出数据的时候，锁死它
// 既违背承诺又让用户只能 SSH 取数。导出 handler 自身仍做完整的
// view/export 作用域校验，豁免的只是 license 只读守卫。
//
// 中间段必须是单个路径段（不含 /），避免 /api/registry-types/x/entries/batch-delete
// 之类的路径借后缀匹配蒙混过关。
var writeExemptPatterns = []struct{ prefix, suffix string }{
	{"/api/registry-types/", "/entries/export"},
}

// WriteExempt 该路径在只读模式下是否仍放行写方法。
func WriteExempt(path string) bool {
	if writeExemptExact[path] {
		return true
	}
	for _, p := range writeExemptPatterns {
		if !strings.HasPrefix(path, p.prefix) || !strings.HasSuffix(path, p.suffix) {
			continue
		}
		mid := path[len(p.prefix) : len(path)-len(p.suffix)]
		if mid != "" && !strings.Contains(mid, "/") {
			return true
		}
	}
	return false
}

// Manager 授权状态机：启动 Reload 一次，此后状态按当前时间动态推导
// （宽限期跨越无需显式翻转），Reload 供后台复查与续期上传触发。
// 并发安全：claims 由 mu 保护，State/Claims 为高频只读路径，用 RWMutex。
type Manager struct {
	pub     ed25519.PublicKey
	path    string // 空 = disabled
	nowFn   func() time.Time
	mu      sync.RWMutex
	claims  *Claims // 最近一次验签通过的 claims；nil = 尚无有效授权
	readErr error   // 最近一次 Reload 的失败原因（文件缺失/验签失败），用于诊断
}

// NewManager 创建 Manager。path 为空即 disabled（不读任何文件）。
// nowFn 主要供测试注入；传 nil 使用 time.Now。
func NewManager(pub ed25519.PublicKey, path string, nowFn func() time.Time) *Manager {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Manager{pub: pub, path: path, nowFn: nowFn}
}

// Path 返回授权文件路径（空 = disabled）。
func (m *Manager) Path() string { return m.path }

// Verify 用 Manager 持有的公钥验签 license 字节（上传校验用，不落盘不切换状态）。
func (m *Manager) Verify(data []byte) (*Claims, error) {
	return Verify(m.pub, data)
}

// Reload 重新读取并验签授权文件。返回值语义：
//   - 文件缺失/不可读：claims 清空 → expired，返回 nil（启动可继续，进入只读）；
//   - 内容非法/验签失败：保留上次有效 claims（不因坏文件降级），返回错误——
//     启动方据以 fail-fast，复查方仅告警，上传方回 400；
//   - 验签通过：更新 claims，返回 nil。
func (m *Manager) Reload() error {
	if m.path == "" {
		m.mu.Lock()
		m.claims, m.readErr = nil, nil
		m.mu.Unlock()
		return nil
	}
	claims, err := ReadFile(m.pub, m.path)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// 文件被删/尚未供给：视为无授权（expired），不视为启动故障。
			m.claims, m.readErr = nil, fmt.Errorf("读取授权文件: %w", err)
			return nil
		}
		m.readErr = err
		return err
	}
	m.claims, m.readErr = claims, nil
	return nil
}

// State 返回当前状态：基于最近有效 claims 与当前时间动态推导。
func (m *Manager) State() State {
	s, _ := m.Snapshot()
	return s
}

// Snapshot 一次性取回状态与最近有效 claims，避免调用方两次加锁间
// 出现状态与 claims 代际错配（自查与上传回显使用）。
func (m *Manager) Snapshot() (State, *Claims) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.stateLocked(), m.claims
}

func (m *Manager) stateLocked() State {
	if m.path == "" {
		return StateDisabled
	}
	if m.claims == nil {
		return StateExpired
	}
	now := m.nowFn()
	switch {
	case now.Before(m.claims.Expires):
		return StateValid
	case now.Before(m.claims.Expires.Add(GracePeriod)):
		return StateGrace
	default:
		return StateExpired
	}
}

// Claims 返回最近一次验签通过的 claims（无有效授权时返回 nil）。
func (m *Manager) Claims() *Claims {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.claims
}

// ReadError 返回最近一次 Reload 的失败原因（诊断用；nil = 正常）。
func (m *Manager) ReadError() error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.readErr
}
