package memory

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

const (
	recallDefaultLimit         = 3
	recallMaxLimit             = 3
	recallDefaultMaxMessages   = 8
	recallHardMaxMessages      = 12
	recallDefaultCandidates    = 24
	recallMaxCandidates        = 100
	recallMaxQueryRunes        = 256
	recallMaxScopeMembers      = 3000
	recallIndexBatch               = 32
	recallEmbedBatch               = 24
	recallIndexIdleInterval        = 60 * time.Second
	recallIndexErrorInitialBackoff = 3 * time.Second
	recallIndexBatchInterval       = 1 * time.Second
	recallIndexMaxBackoff          = 1 * time.Minute
	recallLegacyPruneGrace         = 1 * time.Minute
	recallIndexReportEvery         = 30 * time.Second
	recallCallTimeout          = 8 * time.Second
	recallServiceTimeout       = 20 * time.Second
	recallDefaultMinSimilarity = 0.45
)

// RecallConfig 选择互斥检索路径并配置当前向量模型的相似度下限。
type RecallConfig struct {
	VectorEnabled bool
	MinSimilarity *float64
}

// RecallService 负责计算授权范围、执行所选检索分支并去重。
type RecallService struct {
	store         domain.RecallStore
	embedder      domain.Embedder
	vectorEnabled bool
	minSimilarity float64
}

func NewRecallService(store domain.RecallStore, embedder domain.Embedder, cfg RecallConfig) *RecallService {
	minSimilarity := recallDefaultMinSimilarity
	if cfg.MinSimilarity != nil && !math.IsNaN(*cfg.MinSimilarity) && *cfg.MinSimilarity >= -1 && *cfg.MinSimilarity <= 1 {
		minSimilarity = *cfg.MinSimilarity
	}
	return &RecallService{store: store, embedder: embedder, vectorEnabled: cfg.VectorEnabled, minSimilarity: minSimilarity}
}

func (s *RecallService) Recall(ctx context.Context, session entity.Session, query entity.RecallQuery) (entity.RecallResult, error) {
	result := entity.RecallResult{Diagnostics: entity.RecallDiagnostics{
		Mode: entity.RecallModeNone, Status: entity.RecallStatusUnavailable,
	}}
	// 错误路径保留部分覆盖标志与诊断；正文和面向模型的提示仍保持为空。
	fail := func(status entity.RecallStatus, reason string, err error) (entity.RecallResult, error) {
		result.Diagnostics.Status = status
		result.Diagnostics.Reason = reason
		return entity.RecallResult{Partial: result.Partial, Diagnostics: result.Diagnostics}, err
	}
	if s.store == nil {
		return fail(entity.RecallStatusUnavailable, "store_unconfigured", errors.New("历史检索存储未配置"))
	}
	ctx, cancel := context.WithTimeout(ctx, recallServiceTimeout)
	defer cancel()
	query = clampRecallQuery(query)
	if strings.TrimSpace(query.Text) == "" {
		return fail(entity.RecallStatusSkipped, "empty_query", errors.New("查询内容不能为空"))
	}

	scope, scopePartial, err := s.resolveScope(ctx, session)
	if err != nil {
		return fail(entity.RecallStatusUnavailable, "scope_failed", err)
	}
	if len(scope.SessionKeys) == 0 {
		result.Partial = true
		result.Reasons = []string{"当前会话身份不完整，未执行跨会话检索"}
		result.Diagnostics.Status = entity.RecallStatusSkipped
		result.Diagnostics.Reason = "session_incomplete"
		return result, nil
	}

	if query.From != nil && query.To != nil && *query.From >= *query.To {
		return fail(entity.RecallStatusSkipped, "invalid_time_range", errors.New("from_time 必须早于 to_time"))
	}
	if query.MinSimilarity != nil && (math.IsNaN(*query.MinSimilarity) || math.IsInf(*query.MinSimilarity, 0) || *query.MinSimilarity < -1 || *query.MinSimilarity > 1) {
		return fail(entity.RecallStatusSkipped, "invalid_min_similarity", errors.New("min_similarity 必须在 -1 到 1 之间"))
	}

	if scopePartial {
		result.Partial = true
		result.Reasons = append(result.Reasons, "无法完整确认当前群成员，结果仅覆盖本群历史")
		result.Diagnostics.Issues = append(result.Diagnostics.Issues, "scope_members_incomplete")
	}
	var queryVector []float32
	var vectorModelKey string
	if s.vectorEnabled {
		result.Diagnostics.Mode = entity.RecallModeVector
		if s.embedder == nil || s.embedder.ModelKey() == "" {
			return fail(entity.RecallStatusUnavailable, "embedding_not_initialized", errors.New("向量客户端未初始化"))
		}
		vectorModelKey = s.embedder.ModelKey()
		threshold := s.minSimilarity
		if query.MinSimilarity != nil && *query.MinSimilarity > threshold {
			threshold = *query.MinSimilarity
		}
		query.MinSimilarity = &threshold
		embedCtx, cancel := context.WithTimeout(ctx, recallCallTimeout)
		vectors, embedErr := s.embedder.Embed(embedCtx, []string{query.Text})
		cancel()
		if embedErr != nil {
			return fail(entity.RecallStatusUnavailable, recallFailureCode("embedding", embedErr), embedErr)
		}
		if len(vectors) != 1 || !validVector(vectors[0]) {
			return fail(entity.RecallStatusUnavailable, "invalid_vector", errors.New("向量客户端返回无效向量"))
		}
		queryVector = vectors[0]
	} else {
		result.Diagnostics.Mode = entity.RecallModeKeyword
		result.Reasons = append(result.Reasons, "未配置 embedding 模型，本次仅进行关键词检索")
	}

	// 查询向量维数以本次响应为准，避免并发或首次查询时维数未知。
	coverage, err := s.store.RecallCoverage(ctx, scope, query, vectorModelKey, len(queryVector))
	if err != nil {
		return fail(entity.RecallStatusUnavailable, "coverage_failed", fmt.Errorf("检查记忆索引状态失败: %w", err))
	}
	query.IndexGeneration = coverage.IndexGeneration
	result.Diagnostics.IndexGeneration = coverage.IndexGeneration
	if coverage.Indexing {
		result.Partial = true
		result.Reasons = append(result.Reasons, "部分历史仍在建立检索索引")
		result.Diagnostics.Issues = append(result.Diagnostics.Issues, "indexing")
	}
	if (query.From != nil || query.To != nil) && coverage.UnknownTime {
		result.Partial = true
		result.Reasons = append(result.Reasons, "部分旧摘要没有可确认的对话发生时间，未纳入时间筛选")
		result.Diagnostics.Issues = append(result.Diagnostics.Issues, "unknown_time")
	}
	if (query.From != nil || query.To != nil) && coverage.BoundaryExcluded {
		result.Partial = true
		result.Reasons = append(result.Reasons, "跨越时间边界的历史片段未纳入精确时间筛选")
		result.Diagnostics.Issues = append(result.Diagnostics.Issues, "boundary_excluded")
	}

	if s.vectorEnabled && !coverage.HasReadyVectors && coverage.Indexing {
		return fail(entity.RecallStatusUnavailable, "index_not_ready", errors.New("向量索引尚未就绪"))
	}

	var candidates []entity.RecallCandidate
	if s.vectorEnabled {
		candidates, err = s.store.SearchRecallVectors(ctx, scope, query, queryVector, vectorModelKey, query.Candidates)
		result.Diagnostics.VectorCandidates = len(candidates)
		if err != nil {
			return fail(entity.RecallStatusUnavailable, recallFailureCode("vector_search", err), err)
		}
	} else {
		candidates, err = s.store.SearchRecallLexical(ctx, scope, query, query.Candidates)
		result.Diagnostics.KeywordCandidates = len(candidates)
		if err != nil {
			return fail(entity.RecallStatusUnavailable, "keyword_failed", fmt.Errorf("关键词检索失败: %w", err))
		}
	}
	if len(candidates) > query.Candidates {
		candidates = candidates[:query.Candidates]
	}
	if len(candidates) == 0 {
		result.Reasons = append(result.Reasons, "当前已索引历史中没有找到可靠证据")
		result.Diagnostics.Status = entity.RecallStatusEmpty
		result.Diagnostics.Reason = "no_candidates"
		return result, nil
	}
	loaded, err := s.store.LoadRecallContext(ctx, scope, candidates, query)
	if err != nil {
		return fail(entity.RecallStatusUnavailable, "context_failed", fmt.Errorf("读取召回上下文失败: %w", err))
	}
	result.Items = mergeRecallItems(loaded, query.Limit)
	if len(result.Items) == 0 {
		result.Reasons = append(result.Reasons, "当前已索引历史中没有找到可靠证据")
		result.Diagnostics.Status = entity.RecallStatusEmpty
		result.Diagnostics.Reason = "context_empty"
	} else {
		result.Diagnostics.Status = entity.RecallStatusHit
	}
	return result, nil
}

// recallFailureCode 只转换受控阶段与错误类别，不返回原始错误。
func recallFailureCode(phase string, err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return phase + "_timeout"
	case errors.Is(err, context.Canceled):
		return phase + "_canceled"
	default:
		return phase + "_failed"
	}
}

func (s *RecallService) resolveScope(ctx context.Context, session entity.Session) (entity.RecallScope, bool, error) {
	keys := make(map[string]struct{})
	if session.GroupID != "" {
		keys[session.GroupID] = struct{}{}
		reader, ok := domain.GroupMemberReaderFrom(ctx)
		if !ok {
			return entity.RecallScope{SessionKeys: []string{session.GroupID}}, true, nil
		}
		members, err := reader.ListCurrentMembers(ctx)
		if err != nil {
			return entity.RecallScope{SessionKeys: []string{session.GroupID}}, true, nil
		}
		partial := len(members) > recallMaxScopeMembers
		if partial {
			members = members[:recallMaxScopeMembers]
		}
		for _, uid := range members {
			if !isQQID(uid) {
				partial = true
				continue
			}
			keys["private:"+uid] = struct{}{}
		}
		return sortedRecallScope(keys), partial, nil
	}
	if !isQQID(session.UserID) {
		return entity.RecallScope{}, true, nil
	}
	keys["private:"+session.UserID] = struct{}{}
	return sortedRecallScope(keys), false, nil
}

func isQQID(id string) bool {
	if id == "" || len(id) > 20 {
		return false
	}
	n, err := strconv.ParseInt(id, 10, 64)
	return err == nil && n > 0
}

func sortedRecallScope(keys map[string]struct{}) entity.RecallScope {
	out := entity.RecallScope{SessionKeys: make([]string, 0, len(keys))}
	for key := range keys {
		out.SessionKeys = append(out.SessionKeys, key)
	}
	sort.Strings(out.SessionKeys)
	return out
}

func clampRecallQuery(q entity.RecallQuery) entity.RecallQuery {
	if q.Limit <= 0 {
		q.Limit = recallDefaultLimit
	}
	if q.Limit > recallMaxLimit {
		q.Limit = recallMaxLimit
	}
	if q.MaxMessages <= 0 {
		q.MaxMessages = recallDefaultMaxMessages
	}
	if q.MaxMessages > recallHardMaxMessages {
		q.MaxMessages = recallHardMaxMessages
	}
	if q.Candidates <= 0 {
		q.Candidates = recallDefaultCandidates
	}
	if q.Candidates > recallMaxCandidates {
		q.Candidates = recallMaxCandidates
	}
	if utf8.RuneCountInString(q.Text) > recallMaxQueryRunes {
		r := []rune(q.Text)
		q.Text = string(r[:recallMaxQueryRunes])
	}
	return q
}

func validVector(v []float32) bool {
	if len(v) == 0 {
		return false
	}
	norm := float64(0)
	for _, x := range v {
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return false
		}
		norm += float64(x) * float64(x)
	}
	return norm > 0
}

func mergeRecallItems(candidates []entity.RecallCandidate, limit int) []entity.RecallItem {
	items := make([]entity.RecallItem, 0, limit)
	type messageKey struct {
		id   int64
		text string // 同一条长消息的不同分段不是重复证据
	}
	type summaryKey struct {
		session, text string
		from, to      int64
	}
	seenMessages := make(map[messageKey]bool)
	seenSummaries := make(map[summaryKey]bool)
	for _, c := range candidates {
		if isRecallSummary(c.Document.Kind) {
			if raw, ok := matchingRecallOriginal(c, candidates); ok {
				c = raw // 用有明确对应原文的片段占据纪要的原排序位置。
			}
		}
		doc := c.Document
		item := entity.RecallItem{Kind: doc.Kind, EventFrom: doc.EventFrom, EventTo: doc.EventTo}
		if isRecallSummary(doc.Kind) {
			text := strings.TrimSpace(doc.Text)
			key := summaryKey{doc.SessionKey, text, valueOrZero(doc.EventFrom), valueOrZero(doc.EventTo)}
			if text == "" || seenSummaries[key] {
				continue
			}
			seenSummaries[key] = true
			item.Text = text
		} else {
			for _, msg := range c.Messages {
				key := messageKey{id: msg.ID}
				if doc.Kind == entity.RecallSourceMessageChunk {
					key.text = msg.Text
				}
				if seenMessages[key] {
					continue
				}
				seenMessages[key] = true
				item.Messages = append(item.Messages, msg)
			}
			if len(item.Messages) == 0 {
				continue
			}
			if doc.Kind == entity.RecallSourceMessageChunk && item.Messages[0].Timestamp > 0 {
				from, to := item.Messages[0].Timestamp, item.Messages[len(item.Messages)-1].Timestamp
				item.EventFrom, item.EventTo = &from, &to
			}
		}
		items = append(items, item)
		if len(items) >= limit {
			break
		}
	}
	return items
}

func isRecallSummary(kind string) bool {
	return kind == entity.RecallSourceSummary || kind == entity.RecallSourceSummaryChunk
}

func matchingRecallOriginal(summary entity.RecallCandidate, candidates []entity.RecallCandidate) (entity.RecallCandidate, bool) {
	d := summary.Document
	text := strings.TrimSpace(d.Text)
	if d.EventFrom == nil || d.EventTo == nil || utf8.RuneCountInString(text) < 4 {
		return entity.RecallCandidate{}, false
	}
	for _, c := range candidates {
		raw := c.Document
		if isRecallSummary(raw.Kind) || raw.SessionKey != d.SessionKey || len(c.Messages) == 0 {
			continue
		}
		allWithin := true
		parts := make([]string, 0, len(c.Messages))
		for _, msg := range c.Messages {
			within := msg.Timestamp > 0 && msg.Timestamp >= *d.EventFrom && msg.Timestamp <= *d.EventTo
			body := strings.TrimSpace(msg.Text)
			if within && body == text {
				return c, true
			}
			allWithin = allWithin && within
			parts = append(parts, body)
		}
		if allWithin && strings.Join(parts, "\n") == text {
			return c, true
		}
	}
	return entity.RecallCandidate{}, false
}

func valueOrZero(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

// RecallIndexerOptions 配置后台召回索引器的轮询间隔与时钟，零值走默认生产配置。
type RecallIndexerOptions struct {
	IdleInterval  time.Duration
	BatchInterval time.Duration
	PruneGrace    time.Duration
	Now           func() time.Time
}

// RecallIndexer 以可重入、可恢复的批处理维护 FTS 与 embedding 派生索引。
type RecallIndexer struct {
	store         domain.RecallIndexStore
	embedder      domain.Embedder
	idleInterval  time.Duration
	batchInterval time.Duration
	pruneGrace    time.Duration
	now           func() time.Time
	wakeCh        chan struct{}

	mu         sync.Mutex
	cancel     context.CancelFunc
	done       chan struct{}
	knownDims  int
	dimsProbed bool
}

func NewRecallIndexer(store domain.RecallIndexStore, embedder domain.Embedder, opts ...RecallIndexerOptions) *RecallIndexer {
	var opt RecallIndexerOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	idle := opt.IdleInterval
	if idle <= 0 {
		idle = recallIndexIdleInterval
	}
	batch := opt.BatchInterval
	if batch <= 0 {
		batch = recallIndexBatchInterval
	}
	pruneGrace := opt.PruneGrace
	if pruneGrace <= 0 {
		pruneGrace = recallLegacyPruneGrace
	}
	nowFn := opt.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &RecallIndexer{
		store:         store,
		embedder:      embedder,
		idleInterval:  idle,
		batchInterval: batch,
		pruneGrace:    pruneGrace,
		now:           nowFn,
		wakeCh:        make(chan struct{}, 1),
	}
}

// Notify 在消息或摘要写入后非阻塞唤醒后台索引器，缩短空闲等待延迟。
func (i *RecallIndexer) Notify() {
	if i == nil || i.wakeCh == nil {
		return
	}
	select {
	case i.wakeCh <- struct{}{}:
	default:
	}
}

func (i *RecallIndexer) Start(parent context.Context) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.cancel != nil || i.store == nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	i.cancel = cancel
	i.done = make(chan struct{})
	go func() {
		defer close(i.done)
		i.run(ctx)
	}()
}

func (i *RecallIndexer) Close() error {
	i.mu.Lock()
	cancel, done := i.cancel, i.done
	i.cancel, i.done = nil, nil
	i.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	return nil
}

// recallIndexBatchResult 的 observed 是最近一次列表扫描的样本数；-1 表示未扫描或读取失败。
type recallIndexBatchResult struct {
	observed int
	applied  int
	stage    string
	err      error
}

// recallIndexProgress 仅汇总 worker 已经读取和提交的数据，不额外查询积压总量。
type recallIndexProgress struct {
	mode                    string
	sourceSample            int
	vectorSample            int
	sourcesApplied          int64
	vectorsCommittedBatches int64
	seenBacklog             bool
	caughtUpReported        bool
	activeReported          bool
	lastReport              time.Time
}

func newRecallIndexProgress(vectorEnabled bool, now time.Time) *recallIndexProgress {
	mode := "keyword"
	if vectorEnabled {
		mode = "vector"
	}
	return &recallIndexProgress{mode: mode, sourceSample: -1, vectorSample: -1, lastReport: now}
}

// observe 在首次发现待处理批次、扫空（含失败后恢复），或持续处理约 30 秒时返回里程碑。
// 扫空要求所有已启用的列表均成功；短暂增量不反复触发 caught_up，以免正常写入期间刷屏。
func (p *recallIndexProgress) observe(now time.Time, source, vector recallIndexBatchResult, vectorEnabled bool) string {
	p.sourceSample, p.vectorSample = source.observed, vector.observed
	p.sourcesApplied += int64(source.applied)
	p.vectorsCommittedBatches += int64(vector.applied)
	// 失败会记 retrying；下一次确认扫空时须记恢复，不能停留在失败状态。
	if source.err != nil || (vectorEnabled && vector.err != nil) {
		p.activeReported = true
	}
	workObserved := source.observed > 0 || (vectorEnabled && vector.observed > 0)
	if workObserved && !p.seenBacklog {
		p.seenBacklog, p.activeReported, p.lastReport = true, true, now
		return "backlog"
	}
	caughtUp := source.err == nil && source.observed == 0 &&
		(!vectorEnabled || (vector.err == nil && vector.observed == 0))
	if caughtUp && (!p.caughtUpReported || p.activeReported) {
		p.caughtUpReported, p.activeReported, p.lastReport = true, false, now
		return "caught_up"
	}
	if workObserved && now.Sub(p.lastReport) >= recallIndexReportEvery {
		p.activeReported, p.lastReport = true, now
		return "indexing"
	}
	return ""
}

func (p *recallIndexProgress) log(ctx context.Context, state, stage string, err error) {
	entry := logger.From(ctx).With(
		logger.S("mode", p.mode),
		logger.S("state", state),
		logger.I64("sources_applied_total", p.sourcesApplied),
		// SaveRecallVectors 只返回批次提交状态，不能证明每条条件写入均命中。
		logger.I64("vectors_in_committed_batches_total", p.vectorsCommittedBatches),
		logger.I("source_batch_size_observed", p.sourceSample),
		logger.I("vector_batch_size_observed", p.vectorSample),
	)
	if err != nil {
		cause := "error"
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			cause = "timeout"
		case errors.Is(err, context.Canceled):
			cause = "canceled"
		}
		entry.Warn("记忆召回索引更新失败，后台将重试", logger.S("stage", stage), logger.S("cause", cause))
		return
	}
	entry.Info("记忆召回索引状态")
}

func (i *RecallIndexer) resolveDimensions(ctx context.Context) int {
	if i.embedder == nil {
		return 0
	}
	if d := i.embedder.Dimensions(); d > 0 {
		i.mu.Lock()
		i.knownDims = d
		i.mu.Unlock()
		return d
	}
	i.mu.Lock()
	cached, probed := i.knownDims, i.dimsProbed
	i.mu.Unlock()
	if cached > 0 || probed {
		return cached
	}
	if i.store == nil {
		return 0
	}
	d, err := i.store.LatestRecallVectorDimensions(ctx, i.embedder.ModelKey())
	if err != nil {
		return 0
	}
	i.mu.Lock()
	i.dimsProbed = true
	if d > 0 {
		i.knownDims = d
	}
	i.mu.Unlock()
	return d
}

func (i *RecallIndexer) run(ctx context.Context) {
	errorBackoff := recallIndexErrorInitialBackoff
	wait := func(duration time.Duration, allowWake bool) bool {
		if duration <= 0 {
			return ctx.Err() == nil
		}
		timer := time.NewTimer(duration)
		defer timer.Stop()
		if !allowWake {
			select {
			case <-ctx.Done():
				return false
			case <-timer.C:
				return true
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return true
		case <-i.wakeCh:
			return true
		}
	}
	vectorEnabled := i.embedder != nil
	stats := newRecallIndexProgress(vectorEnabled, i.now())
	stats.log(ctx, "started", "", nil)

	activated := false
	prunePending := false
	var pruneDueAt time.Time
	if gen, err := i.store.ActiveRecallGeneration(ctx); err == nil && gen == entity.RecallIndexChunks {
		activated = true
		prunePending = true
	}
	if ctx.Err() != nil {
		return
	}

	vectorDirty := vectorEnabled
	for {
		select {
		case <-i.wakeCh:
		default:
		}
		source := i.indexSources(ctx)
		if source.applied > 0 {
			vectorDirty = true
		}
		vector := recallIndexBatchResult{observed: -1}
		if vectorEnabled {
			if vectorDirty {
				vector = i.indexVectors(ctx)
				if vector.err == nil && vector.observed == 0 && source.err == nil && source.observed == 0 {
					vectorDirty = false
				}
			} else {
				vector = recallIndexBatchResult{observed: 0}
			}
		}
		// 正常关闭产生的取消不是后台故障。
		if ctx.Err() != nil {
			return
		}
		if !activated && source.err == nil && source.observed == 0 &&
			(!vectorEnabled || (vector.err == nil && vector.observed == 0)) {
			modelKey, dimensions := "", 0
			if vectorEnabled {
				modelKey, dimensions = i.embedder.ModelKey(), i.resolveDimensions(ctx)
			}
			switched, err := i.store.ActivateRecallChunks(ctx, modelKey, dimensions)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				source.stage, source.err = "activate", err
			} else if switched {
				activated = true
				prunePending = true
				pruneDueAt = i.now().Add(i.pruneGrace)
				logger.From(ctx).Info("记忆召回索引已切换", logger.I("index_generation", entity.RecallIndexChunks), logger.S("mode", stats.mode))
			} else if gen, gErr := i.store.ActiveRecallGeneration(ctx); gErr == nil && gen == entity.RecallIndexChunks {
				activated = true
				prunePending = true
			}
		}
		var pruneErr error
		if activated && prunePending && source.err == nil && source.observed == 0 &&
			(!vectorEnabled || !vectorDirty) &&
			(pruneDueAt.IsZero() || !i.now().Before(pruneDueAt)) {
			keepKey := ""
			if vectorEnabled {
				keepKey = i.embedder.ModelKey()
			}
			_, pruneErr = i.store.PruneLegacyRecallIndex(ctx, keepKey)
			if ctx.Err() != nil {
				return
			}
			if pruneErr == nil {
				prunePending = false
			} else {
				pruneDueAt = i.now().Add(i.pruneGrace)
			}
		}
		if state := stats.observe(i.now(), source, vector, vectorEnabled); state != "" {
			stats.log(ctx, state, "", nil)
		}
		if source.err != nil {
			stats.log(ctx, "retrying", source.stage, source.err)
		}
		if vector.err != nil {
			stats.log(ctx, "retrying", vector.stage, vector.err)
		}
		if pruneErr != nil {
			stats.log(ctx, "retrying", "prune_legacy", pruneErr)
		}
		if source.err != nil || vector.err != nil {
			if !wait(errorBackoff, false) {
				return
			}
			errorBackoff *= 2
			if errorBackoff > recallIndexMaxBackoff {
				errorBackoff = recallIndexMaxBackoff
			}
			continue
		}
		errorBackoff = recallIndexErrorInitialBackoff
		if source.applied > 0 || vector.applied > 0 {
			if !wait(i.batchInterval, true) {
				return
			}
			continue
		}
		delay := i.idleInterval
		if prunePending && !pruneDueAt.IsZero() {
			rem := pruneDueAt.Sub(i.now())
			if rem < 10*time.Millisecond {
				rem = 10 * time.Millisecond
			}
			if rem < delay {
				delay = rem
			}
		}
		if !wait(delay, true) {
			return
		}
	}
}

func (i *RecallIndexer) indexSources(ctx context.Context) recallIndexBatchResult {
	batch := recallIndexBatchResult{observed: -1}
	sources, err := i.store.ListDirtyRecallChunkSources(ctx, recallIndexBatch)
	if err != nil {
		batch.stage, batch.err = "list_sources", err
		return batch
	}
	batch.observed = len(sources)
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			batch.stage, batch.err = "context", err
			return batch
		}
		var docs []entity.RecallDocument
		switch source.Kind {
		case entity.RecallSourceMessageChunk:
			rows, err := i.store.LoadRecallChunkMessages(ctx, source)
			if err != nil {
				batch.stage, batch.err = "load_bucket", err
				return batch
			}
			docs = buildRecallMessageChunks(source, rows)
		case entity.RecallSourceSummaryChunk:
			docs = buildRecallSummaryChunks(source)
		}
		applied, err := i.store.ReplaceRecallDocuments(ctx, source, docs)
		if err != nil {
			batch.stage, batch.err = "replace_documents", err
			return batch
		}
		if applied {
			batch.applied++
		}
	}
	return batch
}

func (i *RecallIndexer) indexVectors(ctx context.Context) recallIndexBatchResult {
	batch := recallIndexBatchResult{observed: -1}
	docs, err := i.store.ListPendingRecallChunkVectors(ctx, i.embedder.ModelKey(), i.resolveDimensions(ctx), recallEmbedBatch)
	if err != nil {
		batch.stage, batch.err = "list_vectors", err
		return batch
	}
	batch.observed = len(docs)
	if len(docs) == 0 {
		return batch
	}
	texts := make([]string, len(docs))
	for n := range docs {
		texts[n] = docs[n].Text
	}
	callCtx, cancel := context.WithTimeout(ctx, recallCallTimeout)
	vectors, err := i.embedder.Embed(callCtx, texts)
	cancel()
	if err != nil {
		batch.stage, batch.err = "embedding", err
		return batch
	}
	if len(vectors) != len(docs) {
		batch.stage, batch.err = "validate_vectors", fmt.Errorf("embedding 返回 %d 个向量，与 %d 条文档不匹配", len(vectors), len(docs))
		return batch
	}
	out := make([]entity.RecallVector, len(docs))
	dimensions := 0
	for n, vector := range vectors {
		if !validVector(vector) {
			batch.stage, batch.err = "validate_vectors", fmt.Errorf("embedding 第 %d 个向量无效", n)
			return batch
		}
		if dimensions == 0 {
			dimensions = len(vector)
		} else if len(vector) != dimensions {
			batch.stage, batch.err = "validate_vectors", errors.New("embedding 单批返回了不同维度的向量")
			return batch
		}
		out[n] = entity.RecallVector{DocumentID: docs[n].ID, ContentVersion: docs[n].Version, ModelKey: i.embedder.ModelKey(), Values: vector}
	}
	if err := i.store.SaveRecallVectors(ctx, out); err != nil {
		batch.stage, batch.err = "save_vectors", err
		return batch
	}
	if dimensions > 0 {
		i.mu.Lock()
		i.knownDims = dimensions
		i.dimsProbed = true
		i.mu.Unlock()
	}
	batch.applied = len(out)
	return batch
}
