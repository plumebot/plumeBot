package event

import (
	"context"
	"fmt"
	"time"

	"golang.org/x/time/rate"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
	"plumebot/pkg/ttlcache"
)

const (
	defaultRateLimiterIdleTTL    = 1 * time.Hour
	defaultRateLimiterMaxEntries = 4096
)

// rateLimiter 按会话维护带 IdleTTL 与容量上限的令牌桶。
type rateLimiter struct {
	cfg        config.RateLimitConfig
	idleTTL    time.Duration
	maxEntries int
	now        func() time.Time
	limit      *ttlcache.Cache[string, *rate.Limiter]
}

type rateLimiterOption func(*rateLimiter)

func withRateLimiterBounds(idleTTL time.Duration, maxEntries int) rateLimiterOption {
	return func(r *rateLimiter) {
		r.idleTTL = idleTTL
		r.maxEntries = maxEntries
	}
}

func withRateLimiterClock(nowFn func() time.Time) rateLimiterOption {
	return func(r *rateLimiter) {
		r.now = nowFn
	}
}

func newRateLimiter(cfg config.RateLimitConfig, opts ...rateLimiterOption) *rateLimiter {
	if cfg.Rate <= 0 {
		cfg.Rate = 2
	}
	if cfg.Burst <= 0 {
		cfg.Burst = 20
	}
	if cfg.MaxWaitSeconds <= 0 {
		cfg.MaxWaitSeconds = 10
	}
	r := &rateLimiter{
		cfg:        cfg,
		idleTTL:    defaultRateLimiterIdleTTL,
		maxEntries: defaultRateLimiterMaxEntries,
		now:        time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	r.limit = ttlcache.New[string, *rate.Limiter](ttlcache.Options[string, *rate.Limiter]{
		MaxEntries: r.maxEntries,
		IdleTTL:    r.idleTTL,
		Now:        r.now,
	})
	return r
}

func (r *rateLimiter) wait(ctx context.Context, msg entity.Message) error {
	key := msg.SessionKey()
	scope := "group"
	if msg.MessageType != "group" {
		scope = "user"
	}

	lim := r.limit.GetOrLoad(key, func() *rate.Limiter {
		return rate.NewLimiter(rate.Limit(r.cfg.Rate), r.cfg.Burst)
	})

	timeout := time.Duration(r.cfg.MaxWaitSeconds) * time.Second
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if err := lim.Wait(waitCtx); err != nil {
		// 上游已取消时原样返回，不按限流丢弃
		if ctx.Err() != nil {
			return err
		}
		logOutcome(ctx, msg, OutcomeRateLimited,
			logger.S("scope", scope), logger.S("max_wait", fmt.Sprintf("%ds", r.cfg.MaxWaitSeconds)))
		return entity.ErrRateLimited
	}
	return nil
}

func rateLimitMiddleware(rl *rateLimiter) Middleware {
	return func(next Handler) Handler {
		return func(ctx context.Context, msg entity.Message) error {
			if err := rl.wait(ctx, msg); err != nil {
				return err
			}
			return next(ctx, msg)
		}
	}
}
