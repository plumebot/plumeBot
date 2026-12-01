package memory

import (
	"context"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

const (
	WindowCap                = 100
	CompressionKeep          = 20
	DefaultWindowIdleTTL     = 24 * time.Hour
	DefaultWindowMaxSessions = 1000
	defaultWindowSweepEvery  = 64
)

type WindowOption func(*Window)

func WithWindowBounds(idleTTL time.Duration, maxSessions int) WindowOption {
	return func(w *Window) {
		w.idleTTL = idleTTL
		w.maxSessions = maxSessions
	}
}

func WithWindowClock(nowFn func() time.Time) WindowOption {
	return func(w *Window) {
		if nowFn != nil {
			w.now = nowFn
		}
	}
}

// Window 按会话维护有界上下文窗口，使用每会话锁与墓碑位控制并发淘汰。
type Window struct {
	sessions     sync.Map
	idleTTL      time.Duration
	maxSessions  int
	now          func() time.Time
	sessionCount atomic.Int64
	touchSeq     atomic.Uint64
	writeOps     atomic.Uint64
	sweepMu      sync.Mutex
}

type sessionWindow struct {
	mu         sync.Mutex
	data       []entity.Message
	lastActive time.Time
	lastSeq    uint64
	evicted    bool
}

func NewWindow(opts ...WindowOption) *Window {
	w := &Window{
		idleTTL:     DefaultWindowIdleTTL,
		maxSessions: DefaultWindowMaxSessions,
		now:         time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(w)
		}
	}
	return w
}

func (w *Window) SessionCount() int {
	return int(w.sessionCount.Load())
}

func (w *Window) AppendMessage(ctx context.Context, msg entity.Message) (bool, error) {
	return w.AppendToSession(ctx, msg.SessionKey(), msg)
}

// AppendToSession 追加消息到指定会话窗口，达到容量上限时淘汰最旧消息并返回 true。
func (w *Window) AppendToSession(_ context.Context, sessionID string, msg entity.Message) (bool, error) {
	now := w.now()
	var full bool
	var size int

	for {
		raw, loaded := w.sessions.Load(sessionID)
		if !loaded {
			fresh := &sessionWindow{lastActive: now}
			raw, loaded = w.sessions.LoadOrStore(sessionID, fresh)
			if !loaded {
				w.sessionCount.Add(1)
			}
		}
		sw := raw.(*sessionWindow)
		sw.mu.Lock()
		if sw.evicted {
			// 遇墓碑位时清理旧映射并重试，避免写入孤立窗口
			if w.sessions.CompareAndDelete(sessionID, sw) {
				w.sessionCount.Add(-1)
			}
			sw.mu.Unlock()
			continue
		}
		if loaded && w.isIdleExpired(sw.lastActive, now) {
			// 已过期但尚未清扫时清空旧数据并复用槽位
			sw.data = nil
		}
		sw.lastActive = now
		sw.lastSeq = w.touchSeq.Add(1)

		buf := sw.data
		buf = append(buf, msg)
		full = false
		if len(buf) >= WindowCap {
			full = true
			if len(buf) > WindowCap {
				buf = buf[len(buf)-WindowCap:]
			}
		}
		sw.data = buf
		size = len(buf)
		sw.mu.Unlock()
		break
	}

	if w.maxSessions > 0 && w.sessionCount.Load() > int64(w.maxSessions) {
		w.evict(now, sessionID, true)
	} else if w.idleTTL > 0 && w.writeOps.Add(1)%defaultWindowSweepEvery == 0 {
		w.evict(now, sessionID, false)
	}

	logger.Debug("窗口写入",
		logger.S("session", sessionID),
		logger.S("message_id", msg.MessageID),
		logger.I("size", size), logger.B("full", full))
	return full, nil
}

// GetWindow 返回会话窗口消息的深拷贝副本，不存在或已过期时返回空切片。
func (w *Window) GetWindow(_ context.Context, sessionID string) ([]entity.Message, error) {
	v, ok := w.sessions.Load(sessionID)
	if !ok {
		logger.Debug("窗口读取（空会话）", logger.S("session", sessionID))
		return []entity.Message{}, nil
	}
	now := w.now()
	sw := v.(*sessionWindow)
	sw.mu.Lock()
	if sw.evicted {
		sw.mu.Unlock()
		logger.Debug("窗口读取（已淘汰）", logger.S("session", sessionID))
		return []entity.Message{}, nil
	}
	if w.isIdleExpired(sw.lastActive, now) {
		w.markEvictedLocked(sessionID, sw)
		sw.mu.Unlock()
		logger.Debug("窗口读取（已过期淘汰）", logger.S("session", sessionID))
		return []entity.Message{}, nil
	}
	sw.lastActive = now
	sw.lastSeq = w.touchSeq.Add(1)

	buf := sw.data
	out := make([]entity.Message, len(buf))
	copy(out, buf)
	for i := range out {
		if buf[i].Parts == nil {
			continue
		}
		parts := make([]entity.ContentPart, len(buf[i].Parts))
		copy(parts, buf[i].Parts)
		out[i].Parts = parts
	}
	sw.mu.Unlock()

	logger.Debug("窗口读取", logger.S("session", sessionID), logger.I("size", len(out)))
	return out, nil
}

// ListSessions 返回当前活跃且未过期的会话键列表，不刷新活跃时间。
func (w *Window) ListSessions() ([]string, error) {
	now := w.now()
	var keys []string
	w.sessions.Range(func(k, v any) bool {
		sw := v.(*sessionWindow)
		sw.mu.Lock()
		active := !sw.evicted && !w.isIdleExpired(sw.lastActive, now)
		sw.mu.Unlock()
		if active {
			keys = append(keys, k.(string))
		}
		return true
	})
	sort.Strings(keys)
	logger.Debug("窗口会话列表", logger.I("count", len(keys)))
	return keys, nil
}

// BackfillParts 在锁内以深拷贝更新指定消息的 Parts，用于回填图片描述。
func (w *Window) BackfillParts(_ context.Context, sessionID, messageID string, parts []entity.ContentPart) {
	if messageID == "" {
		return
	}
	v, ok := w.sessions.Load(sessionID)
	if !ok {
		return
	}
	now := w.now()
	sw := v.(*sessionWindow)
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if sw.evicted {
		return
	}
	if w.isIdleExpired(sw.lastActive, now) {
		w.markEvictedLocked(sessionID, sw)
		return
	}
	for i := range sw.data {
		if sw.data[i].MessageID == messageID {
			sw.data[i].Parts = append([]entity.ContentPart(nil), parts...)
			logger.Debug("窗口回填图片描述", logger.S("session", sessionID), logger.S("message_id", messageID))
			return
		}
	}
	logger.Debug("窗口回填未命中（消息已裁/淘汰）", logger.S("session", sessionID), logger.S("message_id", messageID))
}

// RemoveByIDs 从会话窗口移除指定 MessageID 的消息并返回移除数量。
func (w *Window) RemoveByIDs(_ context.Context, sessionID string, ids []string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	v, ok := w.sessions.Load(sessionID)
	if !ok {
		return 0, nil
	}
	now := w.now()
	sw := v.(*sessionWindow)
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if sw.evicted {
		return 0, nil
	}
	if w.isIdleExpired(sw.lastActive, now) {
		w.markEvictedLocked(sessionID, sw)
		return 0, nil
	}

	idSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		idSet[id] = struct{}{}
	}

	buf := sw.data
	kept := buf[:0]
	removed := 0
	for _, m := range buf {
		if _, ok := idSet[m.MessageID]; ok {
			removed++
			continue
		}
		kept = append(kept, m)
	}
	clear(buf[len(kept):])
	sw.data = kept
	logger.Debug("窗口移除（压缩批次）",
		logger.S("session", sessionID), logger.I("removed", removed))
	return removed, nil
}

// PurgeExpired 清理超期闲置和超出数量上限的会话窗口。
func (w *Window) PurgeExpired() int {
	return w.evict(w.now(), "", true)
}

func (w *Window) isIdleExpired(lastActive, now time.Time) bool {
	return w.idleTTL > 0 && now.Sub(lastActive) >= w.idleTTL
}

// 须持 sw.mu 调用
func (w *Window) markEvictedLocked(sessionID string, sw *sessionWindow) {
	sw.evicted = true
	sw.data = nil
	if w.sessions.CompareAndDelete(sessionID, sw) {
		w.sessionCount.Add(-1)
	}
}

type windowCandidate struct {
	key        string
	sw         *sessionWindow
	lastActive time.Time
	lastSeq    uint64
}

func (w *Window) evict(now time.Time, excludeKey string, blocking bool) int {
	if blocking {
		w.sweepMu.Lock()
	} else if !w.sweepMu.TryLock() {
		return 0
	}
	defer w.sweepMu.Unlock()

	removed := 0
	maxRounds := 1
	if w.maxSessions > 0 {
		maxRounds = 2
	}
	for round := 0; round < maxRounds; round++ {
		var candidates []windowCandidate
		w.sessions.Range(func(k, v any) bool {
			key := k.(string)
			sw := v.(*sessionWindow)

			sw.mu.Lock()
			if sw.evicted {
				if w.sessions.CompareAndDelete(key, sw) {
					w.sessionCount.Add(-1)
				}
				sw.mu.Unlock()
				return true
			}
			if key != excludeKey && w.isIdleExpired(sw.lastActive, now) {
				w.markEvictedLocked(key, sw)
				removed++
				sw.mu.Unlock()
				return true
			}
			if w.maxSessions > 0 && key != excludeKey {
				candidates = append(candidates, windowCandidate{
					key:        key,
					sw:         sw,
					lastActive: sw.lastActive,
					lastSeq:    sw.lastSeq,
				})
			}
			sw.mu.Unlock()
			return true
		})

		if w.maxSessions <= 0 {
			break
		}
		excess := int(w.sessionCount.Load()) - w.maxSessions
		if excess <= 0 || len(candidates) == 0 {
			break
		}
		sort.Slice(candidates, func(i, j int) bool {
			if !candidates[i].lastActive.Equal(candidates[j].lastActive) {
				return candidates[i].lastActive.Before(candidates[j].lastActive)
			}
			return candidates[i].lastSeq < candidates[j].lastSeq
		})

		for _, cand := range candidates {
			if int(w.sessionCount.Load()) <= w.maxSessions {
				break
			}
			cand.sw.mu.Lock()
			if !cand.sw.evicted && (cand.sw.lastSeq == cand.lastSeq || w.isIdleExpired(cand.sw.lastActive, now)) {
				w.markEvictedLocked(cand.key, cand.sw)
				removed++
			}
			cand.sw.mu.Unlock()
		}
		if int(w.sessionCount.Load()) <= w.maxSessions {
			break
		}
	}
	return removed
}
