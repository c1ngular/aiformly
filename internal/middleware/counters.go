package middleware

import (
	"net/http"
	"sync/atomic"
	"time"
)

// RequestMetrics 进程内流量计数器（无历史、无持久化）：状态页展示
// 「应用是否在报错」用。零配置、零存储，重启即清零——历史趋势是
// Prometheus 级别的需求，刻意不做。
type RequestMetrics struct {
	Total       atomic.Uint64 // 全部请求（/api/health 豁免，防监视器轮询污染）
	Status4xx   atomic.Uint64
	Status5xx   atomic.Uint64
	Last5xxUnix atomic.Int64 // 最近一次 5xx（unix 秒；0 = 从未）
	last5xxPath atomic.Pointer[string]
	startedAt   time.Time
}

// NewRequestMetrics 创建计数器；startedAt 用于运行时长展示。
func NewRequestMetrics(startedAt time.Time) *RequestMetrics {
	return &RequestMetrics{startedAt: startedAt}
}

// StartedAt 返回进程指标采集起点（应用启动时刻）。
func (m *RequestMetrics) StartedAt() time.Time { return m.startedAt }

// Last5xx 返回最近一次 5xx 的时间与路径；从未发生时 ok=false。
func (m *RequestMetrics) Last5xx() (time.Time, string, bool) {
	if m.Last5xxUnix.Load() == 0 {
		return time.Time{}, "", false
	}
	p := m.last5xxPath.Load()
	path := ""
	if p != nil {
		path = *p
	}
	return time.Unix(m.Last5xxUnix.Load(), 0), path, true
}

// Counters 流量计数中间件：包装 ResponseWriter 捕获状态码后归类计数。
func Counters(m *RequestMetrics) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// 健康检查豁免：监视器高频轮询不污染流量统计
			if r.URL.Path == "/api/health" {
				next.ServeHTTP(w, r)
				return
			}
			m.Total.Add(1)
			cw := &capturedWriter{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(cw, r)
			switch {
			case cw.status >= 500:
				m.Status5xx.Add(1)
				m.Last5xxUnix.Store(time.Now().Unix())
				p := r.URL.Path
				m.last5xxPath.Store(&p)
			case cw.status >= 400:
				m.Status4xx.Add(1)
			}
		})
	}
}

// capturedWriter 捕获 WriteHeader 的状态码（未显式调用则缺省 200）。
type capturedWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *capturedWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *capturedWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

// Flush / Unwrap 透传：保持 http.ResponseController（如超时控制）语义完整。
func (w *capturedWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *capturedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
