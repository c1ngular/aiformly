package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestCounters 流量计数：总数/4xx/5xx 归类、last5xx 记录、health 豁免、缺省 200。
func TestCounters(t *testing.T) {
	m := NewRequestMetrics(time.Now())
	h := Counters(m)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusOK) // 显式 200
		case "/notfound":
			w.WriteHeader(http.StatusNotFound)
		case "/boom":
			w.WriteHeader(http.StatusInternalServerError)
		case "/implicit":
			_, _ = w.Write([]byte("hi")) // 不调用 WriteHeader → 缺省 200
		}
	}))

	runHandler(h, httptest.NewRequest("GET", "/ok", nil))
	runHandler(h, httptest.NewRequest("GET", "/implicit", nil))
	runHandler(h, httptest.NewRequest("GET", "/notfound", nil))
	runHandler(h, httptest.NewRequest("GET", "/boom", nil))

	if m.Total.Load() != 4 {
		t.Errorf("Total = %d, want 4", m.Total.Load())
	}
	if m.Status4xx.Load() != 1 {
		t.Errorf("Status4xx = %d, want 1", m.Status4xx.Load())
	}
	if m.Status5xx.Load() != 1 {
		t.Errorf("Status5xx = %d, want 1", m.Status5xx.Load())
	}
	if _, path, ok := m.Last5xx(); !ok || path != "/boom" {
		t.Errorf("Last5xx 应记录 /boom, got ok=%v path=%q", ok, path)
	}

	// health 豁免：不污染统计
	runHandler(h, httptest.NewRequest("GET", "/api/health", nil))
	if m.Total.Load() != 4 {
		t.Errorf("health 轮询不应计入 Total, Total = %d", m.Total.Load())
	}
}

// TestLast5xxNever 从未发生 5xx 时 Last5xx 返回 ok=false。
func TestLast5xxNever(t *testing.T) {
	m := NewRequestMetrics(time.Now())
	if _, _, ok := m.Last5xx(); ok {
		t.Error("无 5xx 时 ok 应为 false")
	}
	if m.StartedAt().IsZero() {
		t.Error("StartedAt 应为构造时刻")
	}
}
