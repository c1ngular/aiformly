package auth

import (
	"testing"
	"time"
)

// TestLoginRateLimiterDisabled 未启用（max=0）时恒放行。
func TestLoginRateLimiterDisabled(t *testing.T) {
	l := NewLoginRateLimiter(0, time.Minute)
	for i := 0; i < 100; i++ {
		l.Record("1.2.3.4")
	}
	if l.Blocked("1.2.3.4") {
		t.Error("max=0 应为关闭状态，不应拦截")
	}
	l = NewLoginRateLimiter(5, 0)
	l.Record("1.2.3.4")
	if l.Blocked("1.2.3.4") {
		t.Error("window=0 应为关闭状态，不应拦截")
	}
}

// TestLoginRateLimiterWindow 达到上限后拦截；窗口过期后恢复，且重新起窗。
func TestLoginRateLimiterWindow(t *testing.T) {
	l := NewLoginRateLimiter(2, 60*time.Millisecond)

	// 前两次只记录不拦截
	l.Record("1.2.3.4")
	if l.Blocked("1.2.3.4") {
		t.Fatal("失败 1 次不应拦截")
	}
	l.Record("1.2.3.4")
	if !l.Blocked("1.2.3.4") {
		t.Fatal("失败 2 次达到上限应拦截")
	}
	// 未达上限的其他 IP 不受影响
	l.Record("5.6.7.8")
	if l.Blocked("5.6.7.8") {
		t.Fatal("其他 IP 不应被连带拦截")
	}
	// Blocked 只读：重复查询不增加计数
	if !l.Blocked("1.2.3.4") {
		t.Fatal("只读查询不应改变状态")
	}

	// 窗口过期后恢复
	time.Sleep(70 * time.Millisecond)
	if l.Blocked("1.2.3.4") {
		t.Fatal("窗口过期后应放行")
	}
	// 重新起窗：旧计数不复用，单次失败不再拦截
	l.Record("1.2.3.4")
	if l.Blocked("1.2.3.4") {
		t.Fatal("新窗口内单次失败不应拦截")
	}
}

// TestLoginRateLimiterGC 过期窗口被清理，map 不无限增长。
func TestLoginRateLimiterGC(t *testing.T) {
	l := NewLoginRateLimiter(1, 30*time.Millisecond)
	l.Record("1.1.1.1")
	time.Sleep(40 * time.Millisecond)
	l.Record("2.2.2.2") // 触发跨窗口 GC，应清掉 1.1.1.1 的过期窗口
	l.mu.Lock()
	_, exists := l.hits["1.1.1.1"]
	l.mu.Unlock()
	if exists {
		t.Error("过期窗口应被 GC 清理")
	}
}
