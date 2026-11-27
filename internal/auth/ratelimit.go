// 登录失败限流器：按客户端 IP 的固定窗口计数（进程内、零依赖、零存储）。
// 与账号锁定互补：账号锁定防止单账号爆破，本限流缓解跨账号密码喷洒，
// 且失败计在 IP 上，不产生"攻击者故意锁死他人账号"的 DoS 面放大。
// 单实例部署（SQLite）下进程内计数即可，重启清零可接受。
package auth

import (
	"sync"
	"time"
)

// LoginRateLimiter 按 IP 统计登录失败次数；max<=0 或 window<=0 表示关闭。
type LoginRateLimiter struct {
	mu     sync.Mutex
	max    int           // 窗口内允许的最大失败次数
	window time.Duration // 计数窗口
	hits   map[string]*loginWindow
	lastGC time.Time
}

type loginWindow struct {
	start time.Time
	count int
}

// NewLoginRateLimiter 创建限流器；max<=0 或 window<=0 时为关闭状态（恒放行）。
func NewLoginRateLimiter(max int, window time.Duration) *LoginRateLimiter {
	return &LoginRateLimiter{
		max:    max,
		window: window,
		hits:   make(map[string]*loginWindow),
		lastGC: time.Now(),
	}
}

// Blocked 报告该 IP 当前窗口的失败次数是否已达上限（只读，不计数）。
func (l *LoginRateLimiter) Blocked(ip string) bool {
	if l.max <= 0 || l.window <= 0 {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	l.gcLocked(now)
	w, ok := l.hits[ip]
	return ok && w.count >= l.max && now.Sub(w.start) < l.window
}

// Record 记录一次失败尝试；窗口已过期则重新起窗。
func (l *LoginRateLimiter) Record(ip string) {
	if l.max <= 0 || l.window <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	l.gcLocked(now)
	if w, ok := l.hits[ip]; ok && now.Sub(w.start) < l.window {
		w.count++
		return
	}
	l.hits[ip] = &loginWindow{start: now, count: 1}
}

// gcLocked 清理过期窗口控制内存；距上次清理不足一个窗口时跳过。
func (l *LoginRateLimiter) gcLocked(now time.Time) {
	if now.Sub(l.lastGC) < l.window {
		return
	}
	l.lastGC = now
	for ip, w := range l.hits {
		if now.Sub(w.start) >= l.window {
			delete(l.hits, ip)
		}
	}
}
