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

// 上下文窗口容量与会话有界治理常量（轮 = 1 条消息）。
const (
	WindowCap          = 100 // 窗口上限：达到后淘汰最旧并触发压缩信号
	CompressionKeep    = 20  // 一级压缩后保留轮数（P3-003 使用，架构 §4.1「初始 20 轮」）
	DefaultWindowIdleTTL    = 24 * time.Hour // 闲置会话窗口默认过期时长（B-004）
	DefaultWindowMaxSessions = 1000           // 内存中驻留窗口的最大会话数（B-004）
	defaultWindowSweepEvery  = 64             // 写入路径周期性摊还清扫间隔
)

// WindowOption 配置 Window 的有界淘汰参数与时钟函数。
type WindowOption func(*Window)

// WithWindowBounds 设置会话窗口的闲置过期时长与最大会话数（<= 0 表示禁用对应维度）。
func WithWindowBounds(idleTTL time.Duration, maxSessions int) WindowOption {
	return func(w *Window) {
		w.idleTTL = idleTTL
		w.maxSessions = maxSessions
	}
}

// WithWindowClock 注入时钟函数（便于单测与确定性压测控制时间推进）。
func WithWindowClock(nowFn func() time.Time) WindowOption {
	return func(w *Window) {
		if nowFn != nil {
			w.now = nowFn
		}
	}
}

// Window 是按会话维护的上下文窗口，实现 domain.Memory。
// 会话键：群聊=GroupID，私聊="private:"+UserID（避免空 GroupID 的私聊互相串窗）。
// 锁粒度：每会话一把锁（sessionWindow.mu），**不同会话（群/私聊）的窗口操作互不阻塞**；
// 会话注册表用 sync.Map（LoadOrStore 原子 get-or-create，无全局锁）。同一会话内仍串行保序。
// 淘汰协议（B-004）：使用 sessionWindow.evicted 墓碑位 + sw.mu 锁内二次校验 + CompareAndDelete，
// 写路径遇墓碑自动重试 LoadOrStore，杜绝消息写入已被淘汰的孤立切片；严格锁序 sweepMu -> sw.mu。
// 并发约束（B-040 定案：深拷贝 + 安全回填）：GetWindow 深拷贝 Parts，组装/压缩各自持有
// 独立快照，**不存在逃逸数组竞态**；图片描述经 BackfillParts 在窗口锁内写回内部消息，
// 无跨 LLM 持锁，同会话组装与压缩互不阻塞。
type Window struct {
	sessions     sync.Map // sessionKey -> *sessionWindow
	idleTTL      time.Duration
	maxSessions  int
	now          func() time.Time
	sessionCount atomic.Int64
	touchSeq     atomic.Uint64
	writeOps     atomic.Uint64
	sweepMu      sync.Mutex
}

// sessionWindow 是单个会话的窗口条目：自己的锁 + 消息切片 + 活跃时间与墓碑标记。
type sessionWindow struct {
	mu         sync.Mutex
	data       []entity.Message
	lastActive time.Time
	lastSeq    uint64
	evicted    bool
}

// NewWindow 创建空窗口（默认 IdleTTL 24h、MaxSessions 1000，支持 Option 覆盖）。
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

// SessionCount 返回当前注册表中驻留的会话窗口数。
func (w *Window) SessionCount() int {
	return int(w.sessionCount.Load())
}

// AppendMessage 追加一条消息到消息自身会话的窗口（会话键：群聊=GroupID，私聊="private:"+UserID）。
// 达到 WindowCap 上限时淘汰最旧消息并返回压缩触发信号。
func (w *Window) AppendMessage(ctx context.Context, msg entity.Message) (bool, error) {
	return w.AppendToSession(ctx, msg.SessionKey(), msg)
}

// AppendToSession 把消息追加到指定会话的窗口（显式会话键，不依赖消息自身 SessionKey）。
// 供 MemoryService.PersistMessageToSession 持久化 bot 自身回复：私聊下 bot 回复的作者是 botID，
// 其自身 SessionKey() 会派生 "private:"+botID 独立会话，必须显式并入触发消息（用户）的会话，
// bot 回复才进得了用户对话窗（见 event respond 与架构 §4.1 会话键约定）。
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
			// 遇墓碑位：确保清理掉旧映射并解锁重试 LoadOrStore，绝不写入孤立切片。
			if w.sessions.CompareAndDelete(sessionID, sw) {
				w.sessionCount.Add(-1)
			}
			sw.mu.Unlock()
			continue
		}
		if loaded && w.isIdleExpired(sw.lastActive, now) {
			// 闲置已超期但尚未被清扫：先清空旧数据再原地复用本会话槽位。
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
				// 窗口已满：淘汰最旧，保持不超上限。全量数据已落 SQLite，窗口淘汰不丢记忆。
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

// GetWindow 返回会话窗口内消息的副本（时间正序）。会话不存在或已过期时返回空切片。
// B-040 定案：深拷贝（Message 与 Parts 均复制）——调用方对返回切片任意读写都不影响窗口内部，
// 组装/压缩并发各持快照，无逃逸数组竞态。图片描述回填走 BackfillParts（锁内写回）。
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

// ListSessions 返回当前持有活跃未过期窗口的全部会话键，已排序（稳定输出，P7-003 管理前端会话下拉用）。
// 不刷新会话活跃时间，避免只读列表干扰闲置过期判断。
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

// BackfillParts 在窗口锁内把 messageID 对应消息的 Parts 更新为最新副本（含回填的图片描述，B-040）。
// **入窗前深拷贝**：窗口内部持有独立数组，不与该消息的调用方（describeMessage 的 GetWindow 深拷贝）
// 共享——调用方后续继续写 `Parts[j].Description`（循环内逐图描述）不会触碰窗口内部，杜绝逃逸数组竞态。
// 消息已被压缩移除/淘汰（未找到）时静默忽略——描述已持久化，不阻断；
// 空 messageID 直接忽略（与 describeMessage 的空 ID 边角一致，B-041）。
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

// RemoveByIDs 从会话窗口精确移除指定 MessageID 的消息（P3-003 压缩批次归档后调用），
// 返回实际移除数量。并发追加的新消息（ID 不在批次内）不受影响。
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

// PurgeExpired 主动清理所有已超出 IdleTTL 与超出 MaxSessions 的最久未活跃会话，返回清理数量。
func (w *Window) PurgeExpired() int {
	return w.evict(w.now(), "", true)
}

func (w *Window) isIdleExpired(lastActive, now time.Time) bool {
	return w.idleTTL > 0 && now.Sub(lastActive) >= w.idleTTL
}

// markEvictedLocked 必须在已持有 sw.mu 时调用。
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
