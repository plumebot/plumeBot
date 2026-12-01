package web

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

	"plumebot/internal/handler/web/dto/response"
	"plumebot/internal/service/admin"
	"plumebot/pkg/jwt"
	"plumebot/pkg/logger"
	"plumebot/pkg/ttlcache"
)

// 将来源 IP 与派生 trace_id 写入请求上下文，供审计与日志串联使用。
func withClientIP() gin.HandlerFunc {
	return func(c *gin.Context) {
		ip := c.ClientIP()
		ctx := admin.WithClientIP(c.Request.Context(), ip)
		ctx = logger.Context(ctx, logger.S("trace_id", ip))
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

func verifyAuth(mgr *jwt.Manager) gin.HandlerFunc {
	return func(c *gin.Context) {
		l := logger.From(c.Request.Context())
		raw := c.GetHeader("Authorization")
		tok, ok := strings.CutPrefix(raw, "Bearer ")
		if !ok {
			l.Warn("JWT 鉴权失败", logger.S("ip", c.ClientIP()), logger.S("path", c.FullPath()), logger.S("reason", "missing_token"))
			fail(c, http.StatusUnauthorized, response.CodeUnauthorized, "未认证")
			c.Abort()
			return
		}
		claims, err := mgr.Verify(tok)
		if err != nil {
			l.Warn("JWT 鉴权失败", logger.S("ip", c.ClientIP()), logger.S("path", c.FullPath()), logger.Err(err))
			fail(c, http.StatusUnauthorized, response.CodeUnauthorized, "未认证或登录已过期")
			c.Abort()
			return
		}
		c.Set(ctxKeyUsername, claims.Username)
		c.Next()
	}
}

const (
	authRateLimit = 2  // 认证接口每秒速率上限
	authBurst     = 10 // 认证接口突发容量
)

const (
	apiRateLimit = 10 // 通用管理接口每秒速率上限
	apiBurst     = 30 // 通用管理接口突发容量
)

func noStoreCache() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
}

const (
	defaultIPLimiterIdleTTL    = 1 * time.Hour
	defaultIPLimiterMaxEntries = 4096
)

type ipLimiter struct {
	limiters   *ttlcache.Cache[string, *rate.Limiter]
	r          rate.Limit
	b          int
	idleTTL    time.Duration
	maxEntries int
	now        func() time.Time
}

type ipLimiterOption func(*ipLimiter)

func withIPLimiterBounds(idleTTL time.Duration, maxEntries int) ipLimiterOption {
	return func(l *ipLimiter) {
		l.idleTTL = idleTTL
		l.maxEntries = maxEntries
	}
}

func withIPLimiterClock(nowFn func() time.Time) ipLimiterOption {
	return func(l *ipLimiter) {
		l.now = nowFn
	}
}

func newIPLimiter(r rate.Limit, b int, opts ...ipLimiterOption) *ipLimiter {
	l := &ipLimiter{
		r:          r,
		b:          b,
		idleTTL:    defaultIPLimiterIdleTTL,
		maxEntries: defaultIPLimiterMaxEntries,
		now:        time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(l)
		}
	}
	l.limiters = ttlcache.New[string, *rate.Limiter](ttlcache.Options[string, *rate.Limiter]{
		MaxEntries: l.maxEntries,
		IdleTTL:    l.idleTTL,
		Now:        l.now,
	})
	return l
}

func newAPILimiter() *ipLimiter {
	return newIPLimiter(apiRateLimit, apiBurst)
}

func (l *ipLimiter) middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		ip := c.ClientIP()
		lim := l.limiters.GetOrLoad(ip, func() *rate.Limiter {
			return rate.NewLimiter(l.r, l.b)
		})
		if !lim.Allow() {
			logger.From(c.Request.Context()).Warn("admin 接口限流命中",
				logger.S("ip", ip), logger.S("path", c.FullPath()))
			fail(c, http.StatusTooManyRequests, response.CodeBadRequest, "请求过于频繁，请稍后再试")
			c.Abort()
			return
		}
		c.Next()
	}
}
