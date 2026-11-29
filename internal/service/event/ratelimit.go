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

// rateLimiter 按会话（群聊=群ID，私聊=用户ID）维护独立令牌桶。
// 使用有界 IdleTTL + LRU 缓存淘汰长期闲置会话（满桶重建零语义偏差）。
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

// newRateLimiter 创建限流器。空值/非法值兜底由本包负责：
// rate<=0 → 2/s、burst<=0 → 20、max_wait<=0 → 10s。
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

// wait 为 msg 排队等待令牌。超时返回 entity.ErrRateLimited（已记结局行 rate_limited）。
func (r *rateLimiter) wait(ctx context.Context, msg entity.Message) error {
	key := msg.SessionKey()
	scope := "group"
	if msg.MessageType != "group" {
		scope = "user" // 私聊按用户分桶（SessionKey() = "private:"+UserID，群聊 = GroupID）
	}

	lim := r.limit.GetOrLoad(key, func() *rate.Limiter {
		return rate.NewLimiter(rate.Limit(r.cfg.Rate), r.cfg.Burst)
	})

	timeout := time.Duration(r.cfg.MaxWaitSeconds) * time.Second
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if err := lim.Wait(waitCtx); err != nil {
		// 上游 context 已取消：原样上抛，不按限流丢弃。
		// 否则视为限流超时（含 x/time/rate 预判超时直接返回错误的情况）。
		if ctx.Err() != nil {
			return err
		}
		logOutcome(ctx, msg, OutcomeRateLimited,
			logger.S("scope", scope), logger.S("max_wait", fmt.Sprintf("%ds", r.cfg.MaxWaitSeconds)))
		return entity.ErrRateLimited
	}
	return nil
}

// rateLimitMiddleware 为消息排队获取令牌：突发（burst 内）直通，
// 超出后排队等待，超时则拦截并返回 entity.ErrRateLimited。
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
