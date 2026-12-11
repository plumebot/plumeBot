package admin

import (
	"sync"
	"time"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/ttlcache"
)

const (
	directorySyncGroupWindow    = 60 * time.Second // 对齐 QQBot 群信息 30 QPM
	directorySyncGroupLimit     = 30
	directorySyncPrivateWindow  = 1 * time.Second  // 对齐 QQBot 用户信息 10 QPS
	directorySyncPrivateLimit   = 10
	directorySyncTargetCooldown = 3 * time.Second  // 单目标防连点冷却
	directorySyncMaxTargets     = 4096
)

type slidingWindowLimiter struct {
	window time.Duration
	limit  int
	stamps []time.Time
}

func newSlidingWindowLimiter(window time.Duration, limit int) *slidingWindowLimiter {
	return &slidingWindowLimiter{
		window: window,
		limit:  limit,
		stamps: make([]time.Time, 0, limit),
	}
}

func (l *slidingWindowLimiter) check(now time.Time) (time.Duration, bool) {
	if l == nil || l.limit <= 0 {
		return 0, true
	}
	cutoff := now.Add(-l.window)
	keep := 0
	for keep < len(l.stamps) && !l.stamps[keep].After(cutoff) {
		keep++
	}
	if keep > 0 {
		copy(l.stamps, l.stamps[keep:])
		l.stamps = l.stamps[:len(l.stamps)-keep]
	}
	if len(l.stamps) >= l.limit {
		retry := l.stamps[0].Add(l.window).Sub(now)
		if retry <= 0 {
			retry = time.Second
		}
		return retry, false
	}
	return 0, true
}

func (l *slidingWindowLimiter) record(now time.Time) {
	if l == nil || l.limit <= 0 {
		return
	}
	l.stamps = append(l.stamps, now)
}

type directorySyncLimiter struct {
	mu         sync.Mutex
	now        func() time.Time
	groupWin   *slidingWindowLimiter
	privateWin *slidingWindowLimiter
	targets    *ttlcache.Cache[string, time.Time]
}

func newDirectorySyncLimiter(nowFn func() time.Time) *directorySyncLimiter {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &directorySyncLimiter{
		now:        nowFn,
		groupWin:   newSlidingWindowLimiter(directorySyncGroupWindow, directorySyncGroupLimit),
		privateWin: newSlidingWindowLimiter(directorySyncPrivateWindow, directorySyncPrivateLimit),
		targets: ttlcache.New[string, time.Time](ttlcache.Options[string, time.Time]{
			MaxEntries: directorySyncMaxTargets,
			TTL:        directorySyncTargetCooldown,
			Now:        nowFn,
		}),
	}
}

// Allow 校验单目标冷却与平台对应滑动窗口配额，仅在放行时消耗配额。
func (l *directorySyncLimiter) Allow(targetType, targetKey string) (time.Duration, bool) {
	if l == nil {
		return 0, true
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	if until, ok := l.targets.Get(targetKey); ok && now.Before(until) {
		retry := until.Sub(now)
		if retry < time.Second {
			retry = time.Second
		}
		return retry, false
	}

	win := l.groupWin
	if targetType == entity.DirectoryTargetPrivate {
		win = l.privateWin
	}
	if retry, ok := win.check(now); !ok {
		if retry < time.Second {
			retry = time.Second
		}
		return retry, false
	}

	win.record(now)
	l.targets.Set(targetKey, now.Add(directorySyncTargetCooldown))
	return 0, true
}
