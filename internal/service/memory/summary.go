package memory

import (
	"container/list"
	"context"
	"errors"
	"sync"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

const (
	// SummaryCap 是每个会话摘要热链的条数上限（P3-003 验收「摘要总数有上限」）。
	// 追加后超过上限即触发二级融合（全部→1）；融合失败时 FIFO 淘汰最旧兜底。
	SummaryCap = 5

	// summaryReloadLimit 是重启回灌时从归档加载的热链底条数（等于热链上限）。
	summaryReloadLimit = SummaryCap

	// DefaultSummaryIdleTTL 摘要热链闲置过期时长（B-004）。
	DefaultSummaryIdleTTL = 24 * time.Hour
	// DefaultSummaryMaxSessions 摘要热链在内存中驻留的最大会话数（B-004）。
	DefaultSummaryMaxSessions = 1000
)

// SummaryStoreOption 配置 SummaryStore 的闲置过期、容量上限与时钟函数。
type SummaryStoreOption func(*SummaryStore)

// WithSummaryStoreBounds 设置摘要热链的闲置过期时长与最大驻留会话数（<= 0 表示不限制对应维度）。
func WithSummaryStoreBounds(idleTTL time.Duration, maxSessions int) SummaryStoreOption {
	return func(s *SummaryStore) {
		s.idleTTL = idleTTL
		s.maxSessions = maxSessions
	}
}

// WithSummaryStoreClock 注入时钟函数（便于单测与压测控制时间推进）。
func WithSummaryStoreClock(nowFn func() time.Time) SummaryStoreOption {
	return func(s *SummaryStore) {
		if nowFn != nil {
			s.now = nowFn
		}
	}
}

type summarySession struct {
	chatID     string
	chain      []entity.Summary // 热链摘要（旧→新）
	nextSeq    int64            // 下一可用 seq（跨重启/跨淘汰单调递增）
	lastAccess time.Time
	archived   map[int64]bool // 已确认落库归档的 seq，避免冗余 SaveSummary
}

// SummaryStore 管理每个会话的摘要热链（内存）+ 长程归档（SQLite）。
//
// 热链：当前参与对话上下文的最新摘要，参与二级融合与 FIFO 淘汰。
// 归档：离开热链的摘要（被融合覆盖 / 被淘汰 / 闲置会话内存淘汰前归档）落库 conversation_summary 表，
//
//	会话首次触达或淘汰后再次唤醒时惰性回灌最新若干条作为热链底 —— 重启或淘汰后 AI 仍保有长程历史。
//
// 幂等性：落库以 (chat_id, seq) 为键 upsert，回灌的旧摘要再次离开热链时重复归档不产生冗余。
type SummaryStore struct {
	store       domain.Storage
	idleTTL     time.Duration
	maxSessions int
	now         func() time.Time

	mu       sync.Mutex
	ll       *list.List               // MRU 在前、LRU 在尾
	sessions map[string]*list.Element // chatID -> *list.Element(*summarySession)
	pinned   map[string]int           // chatID -> 正在压缩保护的引用计数
}

// NewSummaryStore 创建摘要存储，注入 domain.Storage 用于归档读写。
func NewSummaryStore(store domain.Storage, opts ...SummaryStoreOption) *SummaryStore {
	s := &SummaryStore{
		store:       store,
		idleTTL:     DefaultSummaryIdleTTL,
		maxSessions: DefaultSummaryMaxSessions,
		now:         time.Now,
		ll:          list.New(),
		sessions:    make(map[string]*list.Element),
		pinned:      make(map[string]int),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// SessionCount 返回当前驻留在内存热链中的会话数。
func (s *SummaryStore) SessionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

// Pin 标记指定会话正在进行异步压缩，保护其热链在压缩期间不被淘汰。
func (s *SummaryStore) Pin(chatID string) {
	if chatID == "" {
		return
	}
	s.mu.Lock()
	s.pinned[chatID]++
	s.mu.Unlock()
}

// Unpin 释放指定会话的压缩保护引用计数。
func (s *SummaryStore) Unpin(chatID string) {
	if chatID == "" {
		return
	}
	s.mu.Lock()
	if n := s.pinned[chatID]; n <= 1 {
		delete(s.pinned, chatID)
	} else {
		s.pinned[chatID] = n - 1
	}
	s.mu.Unlock()
}

// ensureLoadedLocked 惰性回灌：会话首次访问（或被淘汰后再次唤醒）时从归档加载最新 summaryReloadLimit 条作为热链底，
// 并将 seq 续号到已归档最大值 +1（保证跨重启/跨淘汰不重复）。加载失败仅记日志，用空热链继续。
func (s *SummaryStore) ensureLoadedLocked(ctx context.Context, chatID string, now time.Time) *summarySession {
	if elem, ok := s.sessions[chatID]; ok {
		sess := elem.Value.(*summarySession)
		if !s.isIdleExpired(sess, now) {
			sess.lastAccess = now
			s.ll.MoveToFront(elem)
			return sess
		}
		// 既定会话已空闲超期：先归档再移除后重新从归档回灌；若归档失败则保留内存状态直接续用。
		if !s.evictSessionLocked(ctx, elem) {
			sess.lastAccess = now
			s.ll.MoveToFront(elem)
			return sess
		}
	}

	sums, err := s.store.ListSummaries(ctx, chatID, summaryReloadLimit)
	if err != nil {
		logger.Warn("回灌摘要失败，使用空热链",
			logger.S("chat_id", chatID), logger.Err(err))
	}
	archived := make(map[int64]bool, len(sums))
	maxSeq := int64(0)
	for _, sum := range sums {
		archived[sum.Seq] = true
		if sum.Seq > maxSeq {
			maxSeq = sum.Seq
		}
	}
	sess := &summarySession{
		chatID:     chatID,
		chain:      sums,
		nextSeq:    maxSeq + 1,
		lastAccess: now,
		archived:   archived,
	}
	elem := s.ll.PushFront(sess)
	s.sessions[chatID] = elem
	s.sweepLocked(ctx, now, chatID)
	return sess
}

// Append 追加一条一级压缩摘要到热链，分配会话内递增 seq，返回该摘要。
// 正常追加路径不立即落库，保持热链语义；仅在离开热链或闲置淘汰前归档。
func (s *SummaryStore) Append(ctx context.Context, chatID string, text string, keywords, decisions []string, eventFrom, eventTo *int64) entity.Summary {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.ensureLoadedLocked(ctx, chatID, now)

	sum := entity.Summary{
		ChatID:    chatID,
		Seq:       sess.nextSeq,
		Text:      text,
		Keywords:  keywords,
		Decisions: decisions,
		CreatedAt: now.Unix(),
		EventFrom: eventFrom,
		EventTo:   eventTo,
	}
	sess.nextSeq++
	sess.chain = append(sess.chain, sum)
	return sum
}

// ReplaceWithFused 把热链整体替换为一条二级融合摘要（全部→1）。
// 被覆盖的旧摘要落库归档；返回新融合摘要。
func (s *SummaryStore) ReplaceWithFused(ctx context.Context, chatID string, text string, keywords, decisions []string, eventFrom, eventTo *int64) entity.Summary {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.ensureLoadedLocked(ctx, chatID, now)

	for _, sum := range sess.chain {
		_ = s.archiveSummaryLocked(ctx, sess, sum)
	}
	fused := entity.Summary{
		ChatID:    chatID,
		Seq:       sess.nextSeq,
		Text:      text,
		Keywords:  keywords,
		Decisions: decisions,
		CreatedAt: now.Unix(),
		EventFrom: eventFrom,
		EventTo:   eventTo,
	}
	sess.nextSeq++
	sess.chain = []entity.Summary{fused}
	return fused
}

// EvictOldest 淘汰热链最旧摘要（FIFO，二级融合失败时的兜底），落库归档后返回该摘要。
func (s *SummaryStore) EvictOldest(ctx context.Context, chatID string) entity.Summary {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.ensureLoadedLocked(ctx, chatID, now)

	if len(sess.chain) == 0 {
		return entity.Summary{}
	}
	evicted := sess.chain[0]
	_ = s.archiveSummaryLocked(ctx, sess, evicted)
	sess.chain = sess.chain[1:]
	return evicted
}

// GetAll 返回热链摘要副本（旧→新）。会话不存在（含归档为空）时返回空切片。
func (s *SummaryStore) GetAll(ctx context.Context, chatID string) []entity.Summary {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.ensureLoadedLocked(ctx, chatID, now)

	out := make([]entity.Summary, len(sess.chain))
	copy(out, sess.chain)
	return out
}

// PurgeExpired 主动清理超期闲置或超限的会话热链（淘汰前先幂等归档），返回成功淘汰的会话数。
func (s *SummaryStore) PurgeExpired(ctx context.Context) int {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sweepLocked(ctx, now, "")
}

// Flush 将内存中全部驻留热链的未归档摘要幂等刷盘，供停机收尾调用。
func (s *SummaryStore) Flush(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var errs []error
	for elem := s.ll.Back(); elem != nil; elem = elem.Prev() {
		sess := elem.Value.(*summarySession)
		for _, sum := range sess.chain {
			if err := s.archiveSummaryLocked(ctx, sess, sum); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func (s *SummaryStore) isIdleExpired(sess *summarySession, now time.Time) bool {
	return s.idleTTL > 0 && now.Sub(sess.lastAccess) >= s.idleTTL
}

// sweepLocked 从链表尾（最旧）扫除所有空闲过期会话；若仍超出 maxSessions 则继续驱逐最旧未加锁会话。
// 若遇正在压缩保护中的会话（pinned > 0）或归档落盘失败，跳过/中止该会话淘汰以保证不丢摘要。
func (s *SummaryStore) sweepLocked(ctx context.Context, now time.Time, excludeChatID string) int {
	removed := 0
	for elem := s.ll.Back(); elem != nil; {
		prev := elem.Prev()
		sess := elem.Value.(*summarySession)
		if sess.chatID != excludeChatID && s.pinned[sess.chatID] == 0 && s.isIdleExpired(sess, now) {
			if s.evictSessionLocked(ctx, elem) {
				removed++
			}
		}
		elem = prev
	}
	if s.maxSessions <= 0 {
		return removed
	}
	for elem := s.ll.Back(); elem != nil && len(s.sessions) > s.maxSessions; {
		prev := elem.Prev()
		sess := elem.Value.(*summarySession)
		if sess.chatID != excludeChatID && s.pinned[sess.chatID] == 0 {
			if s.evictSessionLocked(ctx, elem) {
				removed++
			}
		}
		elem = prev
	}
	return removed
}

// evictSessionLocked 在淘汰前将热链摘要全量幂等归档；任一条落盘失败即中止本次淘汰（保留内存态）。
func (s *SummaryStore) evictSessionLocked(ctx context.Context, elem *list.Element) bool {
	sess := elem.Value.(*summarySession)
	for _, sum := range sess.chain {
		if err := s.archiveSummaryLocked(ctx, sess, sum); err != nil {
			logger.Warn("闲置摘要淘汰前归档失败，保留在内存",
				logger.S("chat_id", sess.chatID), logger.I64("seq", sum.Seq), logger.Err(err))
			return false
		}
	}
	s.ll.Remove(elem)
	delete(s.sessions, sess.chatID)
	return true
}

// archiveSummaryLocked 幂等落库一条摘要；已归档过的 seq 直接跳过，失败记录 Warn 并返回 error。
func (s *SummaryStore) archiveSummaryLocked(ctx context.Context, sess *summarySession, sum entity.Summary) error {
	if sess.archived[sum.Seq] {
		return nil
	}
	if err := s.store.SaveSummary(ctx, sum); err != nil {
		logger.Warn("归档摘要失败",
			logger.S("chat_id", sum.ChatID), logger.I64("seq", sum.Seq), logger.Err(err))
		return err
	}
	if sess.archived == nil {
		sess.archived = make(map[int64]bool)
	}
	sess.archived[sum.Seq] = true
	return nil
}
