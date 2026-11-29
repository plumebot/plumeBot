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

	// defaultSummarySweepBudget 单次写/读路径触发的摊还闲置清扫步数预算。
	defaultSummarySweepBudget = 8
	// defaultSummaryArchiveTimeout 后台摊还淘汰归档的独立超时，避免调用方 ctx 取消打断落库。
	defaultSummaryArchiveTimeout = 5 * time.Second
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

type summaryLock struct {
	mu   sync.Mutex
	refs int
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
// 幂等性与锁序：落库以 (chat_id, seq) 为键 upsert；按会话引用计数锁（cl.mu）串行化同会话回灌与归档，
// 全局索引锁（s.mu）绝不包裹 DB I/O，且严格遵守 cl.mu -> s.mu 的单向锁序。
type SummaryStore struct {
	store       domain.Storage
	idleTTL     time.Duration
	maxSessions int
	now         func() time.Time

	lockMu sync.Mutex
	locks  map[string]*summaryLock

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
		locks:       make(map[string]*summaryLock),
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

func (s *SummaryStore) lockChat(chatID string) *summaryLock {
	s.lockMu.Lock()
	cl, ok := s.locks[chatID]
	if !ok {
		cl = &summaryLock{}
		s.locks[chatID] = cl
	}
	cl.refs++
	s.lockMu.Unlock()

	cl.mu.Lock()
	return cl
}

func (s *SummaryStore) unlockChat(chatID string, cl *summaryLock) {
	cl.mu.Unlock()

	s.lockMu.Lock()
	cl.refs--
	if cl.refs <= 0 && s.locks[chatID] == cl {
		delete(s.locks, chatID)
	}
	s.lockMu.Unlock()
}

// EnsureLoaded 确保指定会话的摘要热链已回灌至内存；若回灌查询失败则返回 error，
// 且绝不将残缺的空会话或回退后的 nextSeq=1 写入内存。
func (s *SummaryStore) EnsureLoaded(ctx context.Context, chatID string) error {
	now := s.now()
	cl := s.lockChat(chatID)
	_, candidates, err := s.ensureLoadedWithChatLock(ctx, chatID, now)
	s.unlockChat(chatID, cl)
	s.sweepCandidates(ctx, candidates)
	return err
}

// ensureLoadedWithChatLock 必须在已持有 chatID 对应会话锁（cl.mu）且未持有 s.mu 时调用。
// 仅在首次回灌时于 s.mu 锁外查询 DB；已在内存中的会话直接刷新活跃时刻并移至表头。
func (s *SummaryStore) ensureLoadedWithChatLock(ctx context.Context, chatID string, now time.Time) (*summarySession, []string, error) {
	s.mu.Lock()
	if elem, ok := s.sessions[chatID]; ok {
		sess := elem.Value.(*summarySession)
		sess.lastAccess = now
		s.ll.MoveToFront(elem)
		s.mu.Unlock()
		return sess, nil, nil
	}
	s.mu.Unlock()

	sums, err := s.store.ListSummaries(ctx, chatID, summaryReloadLimit)
	if err != nil {
		logger.Warn("回灌摘要失败", logger.S("chat_id", chatID), logger.Err(err))
		return nil, nil, err
	}

	maxSeq := int64(0)
	lastFusedIdx := -1
	for i, sum := range sums {
		if sum.Seq > maxSeq {
			maxSeq = sum.Seq
		}
		if sum.Fused {
			lastFusedIdx = i
		}
	}
	// 二级融合摘要（Fused=true）是“全部→1”的屏障：其之前的一级原件已融合进该条，回灌时截断不再重复注入。
	chainSlice := sums
	if lastFusedIdx > 0 {
		chainSlice = sums[lastFusedIdx:]
	}
	chain := append([]entity.Summary(nil), chainSlice...)
	archived := make(map[int64]bool, len(chain))
	for _, sum := range chain {
		archived[sum.Seq] = true
	}

	s.mu.Lock()
	if elem, ok := s.sessions[chatID]; ok {
		sess := elem.Value.(*summarySession)
		sess.lastAccess = now
		s.ll.MoveToFront(elem)
		s.mu.Unlock()
		return sess, nil, nil
	}
	sess := &summarySession{
		chatID:     chatID,
		chain:      chain,
		nextSeq:    maxSeq + 1,
		lastAccess: now,
		archived:   archived,
	}
	elem := s.ll.PushFront(sess)
	s.sessions[chatID] = elem
	candidates := s.collectSweepCandidatesLocked(now, chatID, defaultSummarySweepBudget)
	s.mu.Unlock()
	return sess, candidates, nil
}

// Append 追加一条一级压缩摘要到热链，分配会话内递增 seq，返回该摘要。
// 正常追加路径不立即落库，保持热链语义；仅在离开热链或闲置淘汰前归档。
func (s *SummaryStore) Append(ctx context.Context, chatID string, text string, keywords, decisions []string, eventFrom, eventTo *int64) entity.Summary {
	now := s.now()
	cl := s.lockChat(chatID)
	sess, candidates, err := s.ensureLoadedWithChatLock(ctx, chatID, now)
	if err != nil {
		s.unlockChat(chatID, cl)
		return entity.Summary{}
	}

	s.mu.Lock()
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
	sess.lastAccess = now
	if elem, ok := s.sessions[chatID]; ok {
		s.ll.MoveToFront(elem)
	}
	s.mu.Unlock()

	s.unlockChat(chatID, cl)
	s.sweepCandidates(ctx, candidates)
	return sum
}

// ReplaceWithFused 把热链整体替换为一条二级融合摘要（全部→1）。
// 被覆盖的旧摘要落库归档；返回带有 Fused=true 标记的新融合摘要。
func (s *SummaryStore) ReplaceWithFused(ctx context.Context, chatID string, text string, keywords, decisions []string, eventFrom, eventTo *int64) entity.Summary {
	now := s.now()
	cl := s.lockChat(chatID)
	sess, candidates, err := s.ensureLoadedWithChatLock(ctx, chatID, now)
	if err != nil {
		s.unlockChat(chatID, cl)
		return entity.Summary{}
	}

	s.mu.Lock()
	toArchive := collectUnarchivedLocked(sess)
	s.mu.Unlock()

	savedSeqs := s.archiveBatchOutsideLock(ctx, toArchive)

	s.mu.Lock()
	for _, seq := range savedSeqs {
		markArchivedLocked(sess, seq)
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
		Fused:     true,
	}
	sess.nextSeq++
	sess.chain = []entity.Summary{fused}
	sess.lastAccess = now
	if elem, ok := s.sessions[chatID]; ok {
		s.ll.MoveToFront(elem)
	}
	s.mu.Unlock()

	s.unlockChat(chatID, cl)
	s.sweepCandidates(ctx, candidates)
	return fused
}

// EvictOldest 淘汰热链最旧摘要（FIFO，二级融合失败时的兜底），落库归档后返回该摘要。
func (s *SummaryStore) EvictOldest(ctx context.Context, chatID string) entity.Summary {
	now := s.now()
	cl := s.lockChat(chatID)
	sess, candidates, err := s.ensureLoadedWithChatLock(ctx, chatID, now)
	if err != nil {
		s.unlockChat(chatID, cl)
		return entity.Summary{}
	}

	s.mu.Lock()
	if len(sess.chain) == 0 {
		s.mu.Unlock()
		s.unlockChat(chatID, cl)
		s.sweepCandidates(ctx, candidates)
		return entity.Summary{}
	}
	evicted := sess.chain[0]
	needSave := !sess.archived[evicted.Seq]
	s.mu.Unlock()

	saved := false
	if needSave {
		saved = s.saveSummaryOutsideLock(ctx, evicted) == nil
	}

	s.mu.Lock()
	if saved {
		markArchivedLocked(sess, evicted.Seq)
	}
	if len(sess.chain) > 0 {
		sess.chain = sess.chain[1:]
	}
	sess.lastAccess = now
	if elem, ok := s.sessions[chatID]; ok {
		s.ll.MoveToFront(elem)
	}
	s.mu.Unlock()

	s.unlockChat(chatID, cl)
	s.sweepCandidates(ctx, candidates)
	return evicted
}

// GetAll 返回热链摘要副本（旧→新）。会话不存在（含归档为空或回灌失败）时返回空切片。
func (s *SummaryStore) GetAll(ctx context.Context, chatID string) []entity.Summary {
	now := s.now()
	cl := s.lockChat(chatID)
	sess, candidates, err := s.ensureLoadedWithChatLock(ctx, chatID, now)
	if err != nil {
		s.unlockChat(chatID, cl)
		return []entity.Summary{}
	}

	s.mu.Lock()
	out := make([]entity.Summary, len(sess.chain))
	copy(out, sess.chain)
	s.mu.Unlock()

	s.unlockChat(chatID, cl)
	s.sweepCandidates(ctx, candidates)
	return out
}

// PurgeExpired 主动清理超期闲置或超限的会话热链（淘汰前先幂等归档），返回成功淘汰的会话数。
func (s *SummaryStore) PurgeExpired(ctx context.Context) int {
	now := s.now()
	s.mu.Lock()
	candidates := s.collectSweepCandidatesLocked(now, "", 0)
	s.mu.Unlock()

	removed := 0
	for _, candID := range candidates {
		if ctx.Err() != nil {
			break
		}
		if s.evictSessionByID(ctx, candID) {
			removed++
		}
	}
	return removed
}

// Flush 将内存中全部驻留热链的未归档摘要幂等刷盘，供停机收尾调用。
func (s *SummaryStore) Flush(ctx context.Context) error {
	s.mu.Lock()
	chatIDs := make([]string, 0, len(s.sessions))
	for elem := s.ll.Back(); elem != nil; elem = elem.Prev() {
		sess := elem.Value.(*summarySession)
		chatIDs = append(chatIDs, sess.chatID)
	}
	s.mu.Unlock()

	var errs []error
	for _, chatID := range chatIDs {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		cl := s.lockChat(chatID)
		s.mu.Lock()
		var pending []entity.Summary
		var sess *summarySession
		if elem, ok := s.sessions[chatID]; ok {
			sess = elem.Value.(*summarySession)
			pending = collectUnarchivedLocked(sess)
		}
		s.mu.Unlock()

		var savedSeqs []int64
		for _, sum := range pending {
			if err := s.saveSummaryOutsideLock(ctx, sum); err != nil {
				errs = append(errs, err)
				continue
			}
			savedSeqs = append(savedSeqs, sum.Seq)
		}

		if len(savedSeqs) > 0 {
			s.mu.Lock()
			if elem, ok := s.sessions[chatID]; ok {
				cur := elem.Value.(*summarySession)
				for _, seq := range savedSeqs {
					markArchivedLocked(cur, seq)
				}
			}
			s.mu.Unlock()
		}
		s.unlockChat(chatID, cl)
	}
	return errors.Join(errs...)
}

func (s *SummaryStore) isIdleExpired(sess *summarySession, now time.Time) bool {
	return s.idleTTL > 0 && now.Sub(sess.lastAccess) >= s.idleTTL
}

// collectSweepCandidatesLocked 在已持有 s.mu 时，收集待淘汰的闲置/超限会话 ID（跳过 pinned 与 excludeChatID）。
// idleBudget <= 0 表示扫描全部闲置条目；> 0 表示单次摊还清扫的闲置扫描上限。
func (s *SummaryStore) collectSweepCandidatesLocked(now time.Time, excludeChatID string, idleBudget int) []string {
	var candidates []string
	seen := make(map[string]struct{})

	idleChecked := 0
	for elem := s.ll.Back(); elem != nil; elem = elem.Prev() {
		if idleBudget > 0 && idleChecked >= idleBudget {
			break
		}
		sess := elem.Value.(*summarySession)
		if sess.chatID == excludeChatID || s.pinned[sess.chatID] > 0 {
			continue
		}
		idleChecked++
		if s.isIdleExpired(sess, now) {
			candidates = append(candidates, sess.chatID)
			seen[sess.chatID] = struct{}{}
		} else if idleBudget > 0 {
			// 链表按最近访问有序，未过期即提前结束。
			break
		}
	}

	if s.maxSessions > 0 && len(s.sessions)-len(candidates) > s.maxSessions {
		for elem := s.ll.Back(); elem != nil && len(s.sessions)-len(candidates) > s.maxSessions; elem = elem.Prev() {
			sess := elem.Value.(*summarySession)
			if sess.chatID == excludeChatID || s.pinned[sess.chatID] > 0 {
				continue
			}
			if _, ok := seen[sess.chatID]; ok {
				continue
			}
			candidates = append(candidates, sess.chatID)
			seen[sess.chatID] = struct{}{}
		}
	}
	return candidates
}

// sweepCandidates 使用脱离请求取消信号影响的短超时 context 异步/摊还清理候选会话。
func (s *SummaryStore) sweepCandidates(ctx context.Context, candidates []string) {
	if len(candidates) == 0 {
		return
	}
	archiveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultSummaryArchiveTimeout)
	defer cancel()
	for _, candID := range candidates {
		if archiveCtx.Err() != nil {
			break
		}
		s.evictSessionByID(archiveCtx, candID)
	}
}

// evictSessionByID 在淘汰前将热链摘要全量幂等归档；任一条落盘失败即中止本次淘汰（保留内存态）。
func (s *SummaryStore) evictSessionByID(ctx context.Context, chatID string) bool {
	if ctx.Err() != nil {
		return false
	}
	cl := s.lockChat(chatID)
	defer s.unlockChat(chatID, cl)

	now := s.now()
	s.mu.Lock()
	elem, ok := s.sessions[chatID]
	if !ok || s.pinned[chatID] > 0 {
		s.mu.Unlock()
		return false
	}
	sess := elem.Value.(*summarySession)
	if !s.isIdleExpired(sess, now) && (s.maxSessions <= 0 || len(s.sessions) <= s.maxSessions) {
		s.mu.Unlock()
		return false
	}
	pending := collectUnarchivedLocked(sess)
	s.mu.Unlock()

	var savedSeqs []int64
	for _, sum := range pending {
		if err := s.saveSummaryOutsideLock(ctx, sum); err != nil {
			logger.Warn("闲置摘要淘汰前归档失败，保留在内存",
				logger.S("chat_id", chatID), logger.I64("seq", sum.Seq), logger.Err(err))
			if len(savedSeqs) > 0 {
				s.mu.Lock()
				if curElem, exists := s.sessions[chatID]; exists {
					cur := curElem.Value.(*summarySession)
					for _, seq := range savedSeqs {
						markArchivedLocked(cur, seq)
					}
				}
				s.mu.Unlock()
			}
			return false
		}
		savedSeqs = append(savedSeqs, sum.Seq)
	}

	now = s.now()
	s.mu.Lock()
	elem, ok = s.sessions[chatID]
	if !ok || s.pinned[chatID] > 0 {
		s.mu.Unlock()
		return false
	}
	sess = elem.Value.(*summarySession)
	for _, seq := range savedSeqs {
		markArchivedLocked(sess, seq)
	}
	if !s.isIdleExpired(sess, now) && (s.maxSessions <= 0 || len(s.sessions) <= s.maxSessions) {
		s.mu.Unlock()
		return false
	}
	s.ll.Remove(elem)
	delete(s.sessions, chatID)
	s.mu.Unlock()
	return true
}

func collectUnarchivedLocked(sess *summarySession) []entity.Summary {
	var out []entity.Summary
	for _, sum := range sess.chain {
		if !sess.archived[sum.Seq] {
			out = append(out, sum)
		}
	}
	return out
}

func markArchivedLocked(sess *summarySession, seq int64) {
	if sess.archived == nil {
		sess.archived = make(map[int64]bool)
	}
	sess.archived[seq] = true
}

func (s *SummaryStore) archiveBatchOutsideLock(ctx context.Context, list []entity.Summary) []int64 {
	var saved []int64
	for _, sum := range list {
		if err := s.saveSummaryOutsideLock(ctx, sum); err == nil {
			saved = append(saved, sum.Seq)
		}
	}
	return saved
}

func (s *SummaryStore) saveSummaryOutsideLock(ctx context.Context, sum entity.Summary) error {
	if err := s.store.SaveSummary(ctx, sum); err != nil {
		logger.Warn("归档摘要失败",
			logger.S("chat_id", sum.ChatID), logger.I64("seq", sum.Seq), logger.Err(err))
		return err
	}
	return nil
}
