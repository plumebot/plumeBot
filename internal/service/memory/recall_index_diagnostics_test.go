package memory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

type recallIndexStoreStub struct {
	mu               sync.Mutex
	sources          []entity.RecallSource
	sourceErr        error
	onListSource     func()
	applied          map[int64]bool
	replaceAt        int
	replaceCalls     int
	pending          []entity.RecallDocument
	pendingErr       error
	saveErr          error
	saved            []entity.RecallVector
	activeGen        int
	latestDims       int
	listSourceCalls  int
	listPendingCalls int
	activateCalls    int
	pruneCalls       int
	latestDimsCalls  int
	lastPendingDims  int
	consumeOnApply   bool
	switchOnActivate bool
	pruneErr         error
	activatedAt      time.Time
	firstPruneAt     time.Time
}

func (s *recallIndexStoreStub) ListDirtyRecallChunkSources(context.Context, int) ([]entity.RecallSource, error) {
	s.mu.Lock()
	s.listSourceCalls++
	onList := s.onListSource
	sources := append([]entity.RecallSource(nil), s.sources...)
	err := s.sourceErr
	s.mu.Unlock()
	if onList != nil {
		onList()
	}
	return sources, err
}

func (s *recallIndexStoreStub) ReplaceRecallDocuments(_ context.Context, source entity.RecallSource, _ []entity.RecallDocument) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replaceCalls++
	if s.replaceAt == s.replaceCalls {
		return false, errors.New("replace private detail")
	}
	ok := s.applied[source.ID]
	if ok && s.consumeOnApply {
		s.sources = nil
	}
	return ok, nil
}

func (s *recallIndexStoreStub) ListPendingRecallChunkVectors(_ context.Context, _ string, dims int, _ int) ([]entity.RecallDocument, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listPendingCalls++
	s.lastPendingDims = dims
	return append([]entity.RecallDocument(nil), s.pending...), s.pendingErr
}

func (*recallIndexStoreStub) LoadRecallChunkMessages(context.Context, entity.RecallSource) ([]entity.RecallChunkMessage, error) {
	return nil, nil
}

func (s *recallIndexStoreStub) ActivateRecallChunks(context.Context, string, int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activateCalls++
	if s.switchOnActivate && s.activeGen != entity.RecallIndexChunks {
		s.activeGen = entity.RecallIndexChunks
		s.activatedAt = time.Now()
		return true, nil
	}
	return false, nil
}

func (s *recallIndexStoreStub) ActiveRecallGeneration(context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeGen == 0 {
		return entity.RecallIndexLegacy, nil
	}
	return s.activeGen, nil
}

func (s *recallIndexStoreStub) LatestRecallVectorDimensions(context.Context, string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.latestDimsCalls++
	return s.latestDims, nil
}

func (s *recallIndexStoreStub) PruneLegacyRecallIndex(context.Context, string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneCalls++
	if s.firstPruneAt.IsZero() {
		s.firstPruneAt = time.Now()
	}
	return false, s.pruneErr
}

func (s *recallIndexStoreStub) SaveRecallVectors(_ context.Context, vectors []entity.RecallVector) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveErr != nil {
		return s.saveErr
	}
	s.saved = append(s.saved, vectors...)
	if s.consumeOnApply {
		s.pending = nil
	}
	return nil
}

type recallBatchEmbedderStub struct {
	vectors [][]float32
	err     error
}

func (e recallBatchEmbedderStub) Embed(context.Context, []string) ([][]float32, error) {
	return e.vectors, e.err
}
func (e recallBatchEmbedderStub) ModelKey() string { return "test-model" }
func (e recallBatchEmbedderStub) Dimensions() int  { return 0 }

func TestRecallIndexSourceBatchAppliedCountAndFailureStage(t *testing.T) {
	store := &recallIndexStoreStub{
		sources:   []entity.RecallSource{{ID: 1}, {ID: 2}, {ID: 3}},
		applied:   map[int64]bool{1: true, 2: false, 3: true},
		replaceAt: 3,
	}
	batch := NewRecallIndexer(store, nil).indexSources(context.Background())
	if batch.observed != 3 || batch.applied != 1 || batch.stage != "replace_documents" || batch.err == nil {
		t.Fatalf("已提交源及失败阶段不正确: %+v", batch)
	}
	store = &recallIndexStoreStub{sourceErr: errors.New("private source detail")}
	batch = NewRecallIndexer(store, nil).indexSources(context.Background())
	if batch.observed != -1 || batch.applied != 0 || batch.stage != "list_sources" || batch.err == nil {
		t.Fatalf("列表失败不能报告为空: %+v", batch)
	}
}

func TestRecallIndexVectorBatchCountsAndFailureStages(t *testing.T) {
	pending := []entity.RecallDocument{{ID: 1, Version: 1}, {ID: 2, Version: 1}}
	valid := [][]float32{{1, 0}, {0, 1}}
	tests := []struct {
		name         string
		store        *recallIndexStoreStub
		embedder     recallBatchEmbedderStub
		wantObserved int
		wantApplied  int
		wantStage    string
		wantSaved    int
	}{
		{name: "读取失败", store: &recallIndexStoreStub{pendingErr: errors.New("private")}, wantObserved: -1, wantStage: "list_vectors"},
		{name: "空批次", store: &recallIndexStoreStub{}, wantObserved: 0},
		{name: "embedding 失败", store: &recallIndexStoreStub{pending: pending}, embedder: recallBatchEmbedderStub{err: errors.New("provider body")}, wantObserved: 2, wantStage: "embedding"},
		{name: "数量不匹配", store: &recallIndexStoreStub{pending: pending}, embedder: recallBatchEmbedderStub{vectors: valid[:1]}, wantObserved: 2, wantStage: "validate_vectors"},
		{name: "无效向量", store: &recallIndexStoreStub{pending: pending}, embedder: recallBatchEmbedderStub{vectors: [][]float32{{1}, {0}}}, wantObserved: 2, wantStage: "validate_vectors"},
		{name: "维数不一致", store: &recallIndexStoreStub{pending: pending}, embedder: recallBatchEmbedderStub{vectors: [][]float32{{1}, {1, 0}}}, wantObserved: 2, wantStage: "validate_vectors"},
		{name: "持久化失败", store: &recallIndexStoreStub{pending: pending, saveErr: errors.New("private")}, embedder: recallBatchEmbedderStub{vectors: valid}, wantObserved: 2, wantStage: "save_vectors"},
		{name: "成功提交批次", store: &recallIndexStoreStub{pending: pending}, embedder: recallBatchEmbedderStub{vectors: valid}, wantObserved: 2, wantApplied: 2, wantSaved: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			batch := NewRecallIndexer(tt.store, tt.embedder).indexVectors(context.Background())
			if batch.observed != tt.wantObserved || batch.applied != tt.wantApplied || batch.stage != tt.wantStage || (batch.err != nil) != (tt.wantStage != "") || len(tt.store.saved) != tt.wantSaved {
				t.Fatalf("向量批次不匹配: batch=%+v saved=%d", batch, len(tt.store.saved))
			}
		})
	}
}

func TestRecallIndexProgressRequiresEmptySuccessfulScans(t *testing.T) {
	t0 := time.Unix(0, 0)
	stats := newRecallIndexProgress(true, t0)
	empty := recallIndexBatchResult{observed: 0}
	failed := recallIndexBatchResult{observed: -1, err: errors.New("private")}
	if got := stats.observe(t0, failed, empty, true); got != "" {
		t.Fatalf("源列表失败不能报告扫空: %q", got)
	}
	if got := stats.observe(t0, empty, failed, true); got != "" {
		t.Fatalf("向量列表失败不能报告扫空: %q", got)
	}
	if got := stats.observe(t0, empty, empty, true); got != "caught_up" {
		t.Fatalf("两路扫空应报告 caught_up: %q", got)
	}
	for _, tc := range []struct {
		name           string
		source, vector recallIndexBatchResult
	}{
		{name: "源列表", source: failed, vector: empty},
		{name: "向量列表", source: empty, vector: failed},
	} {
		if got := stats.observe(t0, tc.source, tc.vector, true); got != "" {
			t.Fatalf("%s失败不应报告扫空: %q", tc.name, got)
		}
		if got := stats.observe(t0, empty, empty, true); got != "caught_up" {
			t.Fatalf("%s失败后双空应报告恢复: %q", tc.name, got)
		}
		if got := stats.observe(t0, empty, empty, true); got != "" {
			t.Fatalf("%s恢复后持续空闲不应重复报告: %q", tc.name, got)
		}
	}
	source := recallIndexBatchResult{observed: 2, applied: 1}
	vector := recallIndexBatchResult{observed: 3, applied: 3}
	if got := stats.observe(t0.Add(time.Second), source, vector, true); got != "backlog" {
		t.Fatalf("首次观察到待处理批次: %q", got)
	}
	if got := stats.observe(t0.Add(2*time.Second), empty, empty, true); got != "caught_up" {
		t.Fatalf("实际扫空应报告 caught_up: %q", got)
	}
	if got := stats.observe(t0.Add(3*time.Second), source, empty, true); got != "" {
		t.Fatalf("普通增量不应立即刷 Info: %q", got)
	}
	if got := stats.observe(t0.Add(4*time.Second), empty, empty, true); got != "" {
		t.Fatalf("普通增量扫空不应重复刷 Info: %q", got)
	}
	if got := stats.observe(t0.Add(33*time.Second), source, vector, true); got != "indexing" {
		t.Fatalf("持续工作应定期汇总: %q", got)
	}
	if got := stats.observe(t0.Add(34*time.Second), empty, empty, true); got != "caught_up" {
		t.Fatalf("汇总后扫空应报告 caught_up: %q", got)
	}
	if stats.sourcesApplied != 3 || stats.vectorsCommittedBatches != 6 {
		t.Fatalf("累计数错误: %+v", stats)
	}
	keyword := newRecallIndexProgress(false, t0)
	noVector := recallIndexBatchResult{observed: -1}
	if got := keyword.observe(t0, empty, noVector, false); got != "caught_up" {
		t.Fatalf("纯关键词模式只需源列表成功扫空: %q", got)
	}
	if got := keyword.observe(t0, failed, noVector, false); got != "" {
		t.Fatalf("纯关键词模式源列表失败不应报告扫空: %q", got)
	}
	if got := keyword.observe(t0, empty, noVector, false); got != "caught_up" {
		t.Fatalf("纯关键词模式失败后源列表扫空应报告恢复: %q", got)
	}
	if got := keyword.observe(t0, empty, noVector, false); got != "" {
		t.Fatalf("纯关键词模式恢复后不应重复报告: %q", got)
	}
}

func TestRecallIndexLogsContainOnlySafeStagesAndCounts(t *testing.T) {
	core, observed := observer.New(zapcore.InfoLevel)
	ctx := logger.WithLogger(context.Background(), zap.New(core))
	stats := newRecallIndexProgress(true, time.Unix(0, 0))
	stats.observe(time.Unix(1, 0), recallIndexBatchResult{observed: 2, applied: 1}, recallIndexBatchResult{observed: 3, applied: 0, err: errors.New("private provider body")}, true)
	stats.log(ctx, "retrying", "embedding", fmt.Errorf("private provider body: %w", context.DeadlineExceeded))
	entries := observed.All()
	if len(entries) != 1 || entries[0].Level != zapcore.WarnLevel {
		t.Fatalf("需要一条失败终态: %+v", entries)
	}
	fields := entries[0].ContextMap()
	if fields["mode"] != "vector" || fields["state"] != "retrying" || fields["stage"] != "embedding" || fields["cause"] != "timeout" ||
		fields["sources_applied_total"] != int64(1) || fields["vectors_in_committed_batches_total"] != int64(0) ||
		fields["source_batch_size_observed"] != int64(2) || fields["vector_batch_size_observed"] != int64(3) {
		t.Fatalf("结构化字段不匹配: %+v", fields)
	}
	if strings.Contains(fmt.Sprint(entries), "private") {
		t.Fatal("失败日志不得记录错误正文")
	}
}

func TestRecallIndexShutdownCancellationIsNotFailure(t *testing.T) {
	core, observed := observer.New(zapcore.InfoLevel)
	ctx, cancel := context.WithCancel(logger.WithLogger(context.Background(), zap.New(core)))
	store := &recallIndexStoreStub{sourceErr: context.Canceled, onListSource: cancel}
	NewRecallIndexer(store, nil).run(ctx)
	entries := observed.All()
	if len(entries) != 1 || entries[0].Level != zapcore.InfoLevel || entries[0].ContextMap()["state"] != "started" {
		t.Fatalf("关闭取消不应记故障: %+v", entries)
	}
}

func TestRecallIndexerSteadyStateSkipsVectorAndStatePollingAndWakesOnNotify(t *testing.T) {
	store := &recallIndexStoreStub{
		activeGen:      entity.RecallIndexChunks,
		latestDims:     3,
		applied:        map[int64]bool{11: true},
		consumeOnApply: true,
	}
	embedder := recallBatchEmbedderStub{vectors: [][]float32{{1, 0, 0}}}
	indexer := NewRecallIndexer(store, embedder, RecallIndexerOptions{
		IdleInterval:  25 * time.Millisecond,
		BatchInterval: 10 * time.Millisecond,
		PruneGrace:    10 * time.Millisecond,
	})
	indexer.Start(context.Background())
	defer indexer.Close()

	// 等待经历至少 3 轮空闲周期。
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		store.mu.Lock()
		srcCalls := store.listSourceCalls
		store.mu.Unlock()
		if srcCalls >= 3 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	store.mu.Lock()
	if store.listSourceCalls < 3 {
		store.mu.Unlock()
		t.Fatalf("未观测到预期空闲周期: %d", store.listSourceCalls)
	}
	if store.activateCalls != 0 {
		store.mu.Unlock()
		t.Fatalf("二代已激活态不应重复调用 ActivateRecallChunks，实际=%d", store.activateCalls)
	}
	if store.listPendingCalls != 1 {
		store.mu.Unlock()
		t.Fatalf("稳态空闲期间不应重复扫描待建向量，期望仅首轮 1 次，实际=%d", store.listPendingCalls)
	}
	if store.latestDimsCalls != 1 || store.lastPendingDims != 3 {
		store.mu.Unlock()
		t.Fatalf("向量维数应仅预热探测 1 次并复用: calls=%d dims=%d", store.latestDimsCalls, store.lastPendingDims)
	}
	if store.pruneCalls != 1 {
		store.mu.Unlock()
		t.Fatalf("启动已处于二代时应自动触发 1 次旧代清理，实际=%d", store.pruneCalls)
	}
	store.mu.Unlock()
	if err := indexer.Close(); err != nil {
		t.Fatal(err)
	}

	// 验证长空闲间隔下 Notify 立即唤醒并执行增量源 + 向量化。
	store2 := &recallIndexStoreStub{
		activeGen:      entity.RecallIndexChunks,
		latestDims:     3,
		applied:        map[int64]bool{21: true},
		consumeOnApply: true,
	}
	longIndexer := NewRecallIndexer(store2, embedder, RecallIndexerOptions{
		IdleInterval:  10 * time.Second,
		BatchInterval: 10 * time.Millisecond,
	})
	longIndexer.Start(context.Background())
	defer longIndexer.Close()

	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		store2.mu.Lock()
		doneInit := store2.listPendingCalls == 1 && store2.pruneCalls == 1
		store2.mu.Unlock()
		if doneInit {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	store2.mu.Lock()
	store2.sources = []entity.RecallSource{{Kind: entity.RecallSourceMessageChunk, ID: 21, Version: 1, SessionKey: "g1"}}
	store2.pending = []entity.RecallDocument{{ID: 99, Version: 1, Text: "新消息分块"}}
	store2.mu.Unlock()

	wakeStart := time.Now()
	longIndexer.Notify()

	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		store2.mu.Lock()
		savedCount := len(store2.saved)
		store2.mu.Unlock()
		if savedCount == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	store2.mu.Lock()
	savedCount := len(store2.saved)
	store2.mu.Unlock()
	if savedCount != 1 {
		t.Fatalf("Notify 唤醒后应立即完成增量向量化，saved=%d", savedCount)
	}
	if elapsed := time.Since(wakeStart); elapsed > 2*time.Second {
		t.Fatalf("Notify 唤醒延迟过高: %v", elapsed)
	}
}

type stubMediaDescriber struct{}

func (stubMediaDescriber) Describe(context.Context, entity.ContentPart) (string, error) {
	return "测试图片描述", nil
}

type notifyTestStorage struct {
	domain.Storage
}

func (*notifyTestStorage) SaveMessage(context.Context, string, entity.Message) error { return nil }
func (*notifyTestStorage) UpdateMessageParts(context.Context, string, []entity.ContentPart) error {
	return nil
}
func (*notifyTestStorage) SaveSummary(context.Context, entity.Summary) error { return nil }
func (*notifyTestStorage) ListSummaries(context.Context, string, int) ([]entity.Summary, error) {
	return nil, nil
}
func (*notifyTestStorage) GetGroupProfile(context.Context, string) (*entity.GroupProfile, error) {
	return nil, entity.ErrNotFound
}
func (*notifyTestStorage) GetPersonaByAgent(context.Context, string) (*entity.Persona, error) {
	return nil, entity.ErrNotFound
}
func (*notifyTestStorage) ListMemberFacts(context.Context, string, string) ([]string, error) {
	return nil, nil
}
func (*notifyTestStorage) ListConfirmedJargon(context.Context, string) ([]string, error) {
	return nil, nil
}
func (*notifyTestStorage) UpsertChatGroupMeta(context.Context, string, string, int64) error {
	return nil
}
func (*notifyTestStorage) UpsertChatMemberMeta(context.Context, string, string, string, int64) error {
	return nil
}

func TestMemoryServiceNotifiesRecallOnPersistDescribeAndSummaryArchive(t *testing.T) {
	var notifies atomic.Int32
	svc := NewMemoryServiceWithOptions(
		NewWindow(),
		&notifyTestStorage{},
		nil,
		BuilderConfig{AgentName: "bot", DefaultPersona: "persona"},
		stubMediaDescriber{},
		WithRecallNotifier(func() { notifies.Add(1) }),
	)

	ctx := context.Background()
	msg := entity.Message{
		MessageID: "m-img-1", GroupID: "g1", UserID: "u1", MessageType: "group", Timestamp: 100,
		Parts: []entity.ContentPart{{Type: entity.PartTypeImage, URL: "https://example.com/a.png"}},
	}
	if _, err := svc.PersistMessage(ctx, msg); err != nil {
		t.Fatal(err)
	}
	if got := notifies.Load(); got != 1 {
		t.Fatalf("PersistMessage 后应唤醒 1 次，实际=%d", got)
	}

	if _, err := svc.BuildMessages(ctx, msg, "bot-id"); err != nil {
		t.Fatal(err)
	}
	if got := notifies.Load(); got != 2 {
		t.Fatalf("UpdateMessageParts 描述回填后应唤醒第 2 次，实际=%d", got)
	}

	if err := svc.compressor.summaries.saveSummaryOutsideLock(ctx, entity.Summary{ChatID: "g1", Seq: 1, Text: "摘要"}); err != nil {
		t.Fatal(err)
	}
	if got := notifies.Load(); got != 3 {
		t.Fatalf("SaveSummary 归档后应唤醒第 3 次，实际=%d", got)
	}
}

func TestRecallIndexerGenerationSwitchPruneGraceAndKnownDimsWriteback(t *testing.T) {
	core, observed := observer.New(zapcore.InfoLevel)
	ctx := logger.WithLogger(context.Background(), zap.New(core))

	store := &recallIndexStoreStub{
		activeGen:        entity.RecallIndexLegacy,
		switchOnActivate: true,
		latestDims:       0,
		applied:          map[int64]bool{31: true},
		pending:          []entity.RecallDocument{{ID: 1, Version: 1, Text: "首条分块"}},
		consumeOnApply:   true,
		pruneErr:         errors.New("private prune detail"),
	}
	embedder := recallBatchEmbedderStub{vectors: [][]float32{{1, 0, 0}}}
	indexer := NewRecallIndexer(store, embedder, RecallIndexerOptions{
		IdleInterval:  10 * time.Second,
		BatchInterval: 10 * time.Millisecond,
		PruneGrace:    60 * time.Millisecond,
	})
	indexer.Start(ctx)
	defer indexer.Close()

	// 1. 等待完成首轮向量化、切至二代，并在满首个 PruneGrace 后执行第 1 次清理（预期失败并输出脱敏 Warn）。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		store.mu.Lock()
		ready := store.activateCalls == 1 && store.pruneCalls >= 1
		store.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	store.mu.Lock()
	actCalls, firstPruneCalls := store.activateCalls, store.pruneCalls
	actAt, firstPruneAt := store.activatedAt, store.firstPruneAt
	store.pruneErr = nil
	store.mu.Unlock()

	if actCalls != 1 {
		t.Fatalf("应恰好触发 1 次 ActivateRecallChunks 切换，实际=%d", actCalls)
	}
	if firstPruneCalls < 1 || actAt.IsZero() || firstPruneAt.IsZero() {
		t.Fatalf("满 PruneGrace 后应自动触发旧代清理: pruneCalls=%d actAt=%v pruneAt=%v", firstPruneCalls, actAt, firstPruneAt)
	}
	if gap := firstPruneAt.Sub(actAt); gap < 40*time.Millisecond {
		t.Fatalf("二代切换后应等待 PruneGrace 宽限期再清理，实际间隔过短: %v", gap)
	}

	foundPruneWarn := false
	for _, entry := range observed.All() {
		if strings.Contains(fmt.Sprint(entry), "private") {
			t.Fatalf("后台索引日志不得泄露错误正文: %+v", entry)
		}
		if entry.Level == zapcore.WarnLevel &&
			entry.ContextMap()["stage"] == "prune_legacy" &&
			entry.ContextMap()["cause"] == "error" {
			foundPruneWarn = true
		}
	}
	if !foundPruneWarn {
		t.Fatalf("PruneLegacyRecallIndex 失败应输出 stage=prune_legacy 的脱敏 Warn，实际=%+v", observed.All())
	}

	// 2. 清除故障后，等待下一个 PruneGrace 重试成功并停止重复清理。
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		store.mu.Lock()
		retried := store.pruneCalls > firstPruneCalls
		store.mu.Unlock()
		if retried {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	store.mu.Lock()
	afterSuccessPrunes := store.pruneCalls
	store.mu.Unlock()
	if afterSuccessPrunes <= firstPruneCalls {
		t.Fatalf("清除故障后应在下个宽限期重试成功: before=%d after=%d", firstPruneCalls, afterSuccessPrunes)
	}
	time.Sleep(100 * time.Millisecond)
	store.mu.Lock()
	stablePrunes := store.pruneCalls
	store.mu.Unlock()
	if stablePrunes != afterSuccessPrunes {
		t.Fatalf("清理成功后不应重复触发 PruneLegacyRecallIndex: %d -> %d", afterSuccessPrunes, stablePrunes)
	}

	// 3. 空库首启（latestDims=0 且 embedder.Dimensions()=0）在首批写入后应回写 knownDims=3。
	store.mu.Lock()
	store.sources = []entity.RecallSource{{Kind: entity.RecallSourceMessageChunk, ID: 31, Version: 1, SessionKey: "g1"}}
	store.pending = []entity.RecallDocument{{ID: 2, Version: 1, Text: "新增分块"}}
	store.mu.Unlock()
	indexer.Notify()

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		store.mu.Lock()
		saved := len(store.saved)
		store.mu.Unlock()
		if saved >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	store.mu.Lock()
	savedCount, lastDims := len(store.saved), store.lastPendingDims
	store.mu.Unlock()
	if savedCount != 2 || lastDims != 3 {
		t.Fatalf("首批写入后应回写 knownDims=3 并在后续查询复用: saved=%d lastPendingDims=%d", savedCount, lastDims)
	}
}
