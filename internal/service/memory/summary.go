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
	SummaryCap                   = 5
	summaryReloadLimit           = SummaryCap
	DefaultSummaryIdleTTL        = 24 * time.Hour
	DefaultSummaryMaxSessions    = 1000
	defaultSummarySweepBudget    = 8
	defaultSummaryArchiveTimeout = 5 * time.Second
)

type SummaryStoreOption func(*SummaryStore)

func WithSummaryStoreBounds(idleTTL time.Duration, maxSessions int) SummaryStoreOption {
	return func(s *SummaryStore) {
		s.idleTTL = idleTTL
		s.maxSessions = maxSessions
	}
}

func WithSummaryStoreClock(nowFn func() time.Time) SummaryStoreOption {
	return func(s *SummaryStore) {
		if nowFn != nil {
			s.now = nowFn
		}
	}
}

func WithSummaryStoreOnArchive(fn func()) SummaryStoreOption {
	return func(s *SummaryStore) {
		s.onArchive = fn
	}
}

type summaryLock struct {
	mu   sync.Mutex
	refs int
}

type summarySession struct {
	chatID     string
	chain      []entity.Summary
	nextSeq    int64
	lastAccess time.Time
	archived   map[int64]bool
}

// SummaryStore 管理会话摘要热链与归档，锁序固定为先 cl.mu 后 s.mu 且不持 s.mu 做 DB IO。
type SummaryStore struct {
	store       domain.Storage
	idleTTL     time.Duration
	maxSessions int
	now         func() time.Time
	onArchive   func()

	lockMu sync.Mutex
	locks  map[string]*summaryLock

	mu       sync.Mutex
	ll       *list.List
	sessions map[string]*list.Element
	pinned   map[string]int
}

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

func (s *SummaryStore) SessionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

// Pin 标记会话正在压缩，防止热链被淘汰。
func (s *SummaryStore) Pin(chatID string) {
	if chatID == "" {
		return
	}
	s.mu.Lock()
	s.pinned[chatID]++
	s.mu.Unlock()
}

// Unpin 释放会话的压缩保护计数。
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

// EnsureLoaded 确保指定会话的摘要热链已从归档回灌到内存。
func (s *SummaryStore) EnsureLoaded(ctx context.Context, chatID string) error {
	now := s.now()
	cl := s.lockChat(chatID)
	_, candidates, err := s.ensureLoadedWithChatLock(ctx, chatID, now)
	s.unlockChat(chatID, cl)
	s.sweepCandidates(ctx, candidates)
	return err
}

// 调用方须已持有 cl.mu 且未持有 s.mu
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
	// 融合摘要已覆盖之前的一级摘要，回灌时从最后一条融合摘要截断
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

// Append 追加一条一级摘要到会话热链并分配递增序号。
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

// ReplaceWithFused 归档当前热链并替换为一条融合摘要。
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

// EvictOldest 淘汰并归档热链中最旧的一条摘要。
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

// GetAll 返回指定会话摘要热链的副本。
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

// PurgeExpired 归档并清理超期闲置或超限的会话热链。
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

// Flush 将内存中所有未归档摘要幂等刷盘。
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

// 须持 s.mu 调用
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
	if s.onArchive != nil {
		s.onArchive()
	}
	return nil
}
