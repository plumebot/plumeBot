package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"
)

func performLimiterRequest(r *gin.Engine, ip string) int {
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.RemoteAddr = ip + ":12345"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code
}

func TestIPLimiterBurstAnd429(t *testing.T) {
	gin.SetMode(gin.TestMode)
	lim := newIPLimiter(rate.Limit(0.001), 2)

	r := gin.New()
	r.GET("/test", lim.middleware(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	if code := performLimiterRequest(r, "10.0.0.1"); code != http.StatusOK {
		t.Fatalf("第 1 次请求应放行, 实际 %d", code)
	}
	if code := performLimiterRequest(r, "10.0.0.1"); code != http.StatusOK {
		t.Fatalf("第 2 次突发请求应放行, 实际 %d", code)
	}
	if code := performLimiterRequest(r, "10.0.0.1"); code != http.StatusTooManyRequests {
		t.Fatalf("超出 burst 应返回 429, 实际 %d", code)
	}
	// 其他 IP 隔离不受影响
	if code := performLimiterRequest(r, "10.0.0.2"); code != http.StatusOK {
		t.Fatalf("不同 IP 应独立放行, 实际 %d", code)
	}
}

func TestIPLimiterBoundedLRUEvictionAndIdleTTL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	lim := newIPLimiter(
		rate.Limit(0.001),
		1,
		withIPLimiterBounds(10*time.Minute, 2),
		withIPLimiterClock(func() time.Time { return now }),
	)

	r := gin.New()
	r.GET("/test", lim.middleware(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	// 10.0.0.1 耗尽突发后依次写入 10.0.0.2、10.0.0.3，触发 MaxEntries=2 淘汰 10.0.0.1。
	if code := performLimiterRequest(r, "10.0.0.1"); code != http.StatusOK {
		t.Fatalf("10.0.0.1 首次应放行, 实际 %d", code)
	}
	if code := performLimiterRequest(r, "10.0.0.1"); code != http.StatusTooManyRequests {
		t.Fatalf("10.0.0.1 二次应 429, 实际 %d", code)
	}
	_ = performLimiterRequest(r, "10.0.0.2")
	_ = performLimiterRequest(r, "10.0.0.3")
	if got := lim.limiters.Len(); got != 2 {
		t.Fatalf("IP 限流器条目数应封顶为 2, 实际 %d", got)
	}

	// 10.0.0.1 已被淘汰，重建后重新获得 burst=1 放行资格。
	if code := performLimiterRequest(r, "10.0.0.1"); code != http.StatusOK {
		t.Fatalf("10.0.0.1 淘汰重建后应放行, 实际 %d", code)
	}

	// 推进时钟超出 IdleTTL，过期条目清扫归零。
	now = now.Add(11 * time.Minute)
	if purged := lim.limiters.PurgeExpired(); purged != 2 {
		t.Fatalf("空闲过期应清理 2 条 IP 记录, 实际 %d", purged)
	}
	if got := lim.limiters.Len(); got != 0 {
		t.Fatalf("过期清扫后 Len() = %d, 期望 0", got)
	}
}
