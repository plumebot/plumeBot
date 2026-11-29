package event

import (
	"context"
	"errors"
	"testing"
	"time"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/config"
)

func groupMsg(id string) entity.Message {
	return entity.Message{MessageID: id, GroupID: "g1", UserID: "u1", MessageType: "group"}
}

func TestRateLimiterBurstPassThrough(t *testing.T) {
	rl := newRateLimiter(config.RateLimitConfig{Rate: 1, Burst: 2, MaxWaitSeconds: 10})
	for i := 0; i < 2; i++ {
		if err := rl.wait(context.Background(), groupMsg("m1")); err != nil {
			t.Fatalf("突发消息 #%d 应直通，实际报错: %v", i+1, err)
		}
	}
}

func TestRateLimiterQueueThenPass(t *testing.T) {
	rl := newRateLimiter(config.RateLimitConfig{Rate: 100, Burst: 1, MaxWaitSeconds: 10})
	if err := rl.wait(context.Background(), groupMsg("m1")); err != nil {
		t.Fatalf("第 1 条应直通: %v", err)
	}
	// 第 2 条需等待令牌：rate=100/s 下 10ms 内应放行
	start := time.Now()
	if err := rl.wait(context.Background(), groupMsg("m2")); err != nil {
		t.Fatalf("排队消息应放行: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 5*time.Millisecond {
		t.Fatalf("排队消息应等待令牌，实际仅耗时 %v", elapsed)
	}
}

func TestRateLimiterTimeoutReturnsSentinel(t *testing.T) {
	rl := newRateLimiter(config.RateLimitConfig{Rate: 0.001, Burst: 1, MaxWaitSeconds: 1})
	if err := rl.wait(context.Background(), groupMsg("m1")); err != nil {
		t.Fatalf("第 1 条应直通: %v", err)
	}
	err := rl.wait(context.Background(), groupMsg("m2"))
	if !errors.Is(err, entity.ErrRateLimited) {
		t.Fatalf("超时应返回 entity.ErrRateLimited，实际: %v", err)
	}
}

func TestRateLimiterKeyIsolation(t *testing.T) {
	rl := newRateLimiter(config.RateLimitConfig{Rate: 0.001, Burst: 1, MaxWaitSeconds: 1})
	if err := rl.wait(context.Background(), groupMsg("m1")); err != nil {
		t.Fatalf("群 g1 第 1 条应直通: %v", err)
	}
	// 另一群不受影响
	other := entity.Message{MessageID: "m1", GroupID: "g2", UserID: "u1", MessageType: "group"}
	if err := rl.wait(context.Background(), other); err != nil {
		t.Fatalf("群 g2 应独立放行: %v", err)
	}
	// 私聊按用户独立
	private := entity.Message{MessageID: "m1", GroupID: "", UserID: "u1", MessageType: "private"}
	if err := rl.wait(context.Background(), private); err != nil {
		t.Fatalf("私聊应独立放行: %v", err)
	}
}

func TestRateLimitMiddlewareStopsChainOnTimeout(t *testing.T) {
	rl := newRateLimiter(config.RateLimitConfig{Rate: 0.001, Burst: 1, MaxWaitSeconds: 1})
	rl.wait(context.Background(), groupMsg("m1")) // 耗尽令牌

	called := false
	h := rateLimitMiddleware(rl)(func(ctx context.Context, msg entity.Message) error {
		called = true
		return nil
	})
	err := h(context.Background(), groupMsg("m2"))
	if !errors.Is(err, entity.ErrRateLimited) {
		t.Fatalf("应返回 ErrRateLimited，实际: %v", err)
	}
	if called {
		t.Fatal("超时丢弃时不应调用后续 handler")
	}
}

// 上游 context 取消不应被归因为限流超时，应原样上抛。
func TestRateLimiterUpstreamCancelNotRateLimited(t *testing.T) {
	rl := newRateLimiter(config.RateLimitConfig{Rate: 0.001, Burst: 1, MaxWaitSeconds: 10})
	rl.wait(context.Background(), groupMsg("m1")) // 耗尽令牌

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 先取消，模拟上游终止

	err := rl.wait(ctx, groupMsg("m2"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("上游取消应返回 context.Canceled，实际: %v", err)
	}
}

// 零值配置应回落到本包默认：rate=2、burst=20、max_wait=10。
func TestRateLimiterZeroConfigFallsBack(t *testing.T) {
	rl := newRateLimiter(config.RateLimitConfig{})
	if rl.cfg.Rate != 2 {
		t.Errorf("Rate 应回落为 2，实际 %v", rl.cfg.Rate)
	}
	if rl.cfg.Burst != 20 {
		t.Errorf("Burst 应回落为 20，实际 %v", rl.cfg.Burst)
	}
	if rl.cfg.MaxWaitSeconds != 10 {
		t.Errorf("MaxWaitSeconds 应回落为 10，实际 %v", rl.cfg.MaxWaitSeconds)
	}
}

// 合法配置不应被改写。
func TestRateLimiterValidConfigPreserved(t *testing.T) {
	rl := newRateLimiter(config.RateLimitConfig{Rate: 5, Burst: 30, MaxWaitSeconds: 15})
	if rl.cfg.Rate != 5 || rl.cfg.Burst != 30 || rl.cfg.MaxWaitSeconds != 15 {
		t.Errorf("合法配置被改写: %+v", rl.cfg)
	}
}

func TestRateLimiterIdleEvictionAndCapacityCap(t *testing.T) {
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	rl := newRateLimiter(
		config.RateLimitConfig{Rate: 0.001, Burst: 1, MaxWaitSeconds: 1},
		withRateLimiterBounds(10*time.Minute, 2),
		withRateLimiterClock(func() time.Time { return now }),
	)

	g1 := entity.Message{MessageID: "1", GroupID: "g1", UserID: "u1", MessageType: "group"}
	g2 := entity.Message{MessageID: "2", GroupID: "g2", UserID: "u1", MessageType: "group"}
	g3 := entity.Message{MessageID: "3", GroupID: "g3", UserID: "u1", MessageType: "group"}

	// g1 耗尽 burst=1 后继续访问 g2、g3（容量上限 2 驱逐 g1）。
	if err := rl.wait(context.Background(), g1); err != nil {
		t.Fatalf("g1 首次应直通: %v", err)
	}
	if err := rl.wait(context.Background(), g2); err != nil {
		t.Fatalf("g2 首次应直通: %v", err)
	}
	if err := rl.wait(context.Background(), g3); err != nil {
		t.Fatalf("g3 首次应直通: %v", err)
	}
	if got := rl.limit.Len(); got != 2 {
		t.Fatalf("容量上限应限制为 2, 实际 %d", got)
	}

	// g1 被驱逐后重建新满桶应可立即直通，无需等待慢速补充。
	if err := rl.wait(context.Background(), g1); err != nil {
		t.Fatalf("g1 被淘汰后重建应直通: %v", err)
	}

	// 推进时钟超出 IdleTTL，清扫后条目数归零。
	now = now.Add(11 * time.Minute)
	if purged := rl.limit.PurgeExpired(); purged != 2 {
		t.Fatalf("空闲过期应清理 2 项, 实际 %d", purged)
	}
	if got := rl.limit.Len(); got != 0 {
		t.Fatalf("过期清理后 Len() = %d, 期望 0", got)
	}
}

func TestEventServiceRateLimiterOptionsAndObservability(t *testing.T) {
	var nilSvc *EventService
	if got := nilSvc.RateLimiterLen(); got != 0 {
		t.Fatalf("nil EventService.RateLimiterLen() = %d, 期望 0", got)
	}
	if got := nilSvc.PurgeExpiredRateLimiters(); got != 0 {
		t.Fatalf("nil EventService.PurgeExpiredRateLimiters() = %d, 期望 0", got)
	}

	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	svc := NewEventService(
		nil,
		nil,
		nil,
		nil,
		config.MiddlewareConfig{
			RateLimit:      config.RateLimitConfig{Rate: 100, Burst: 10, MaxWaitSeconds: 1},
			SensitiveWords: []string{"拦截词"},
		},
		"999001",
		"PlumeBot",
		WithRateLimiterBounds(10*time.Minute, 2),
		WithRateLimiterClock(func() time.Time { return now }),
	)

	if got := svc.RateLimiterLen(); got != 0 {
		t.Fatalf("初始 RateLimiterLen() = %d, 期望 0", got)
	}

	sendBlocked := func(gid string) {
		t.Helper()
		err := svc.HandleMessage(context.Background(), entity.Message{
			MessageID:   "m-" + gid,
			GroupID:     gid,
			UserID:      "u1",
			MessageType: "group",
			Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "包含 拦截词 的消息"}},
		})
		if !errors.Is(err, entity.ErrSensitiveWord) {
			t.Fatalf("期望穿过限流后命中敏感词返回 ErrSensitiveWord, 实际: %v", err)
		}
	}

	sendBlocked("g1")
	sendBlocked("g2")
	sendBlocked("g3") // 容量上限 2 驱逐 g1

	if got := svc.RateLimiterLen(); got != 2 {
		t.Fatalf("容量上限 2 下 RateLimiterLen() = %d, 期望 2", got)
	}

	now = now.Add(11 * time.Minute)
	if purged := svc.PurgeExpiredRateLimiters(); purged != 2 {
		t.Fatalf("PurgeExpiredRateLimiters() = %d, 期望 2", purged)
	}
	if got := svc.RateLimiterLen(); got != 0 {
		t.Fatalf("清扫后 RateLimiterLen() = %d, 期望 0", got)
	}
}
