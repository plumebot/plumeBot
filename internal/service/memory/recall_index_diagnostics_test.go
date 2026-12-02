package memory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

type recallIndexStoreStub struct {
	sources      []entity.RecallSource
	sourceErr    error
	onListSource func()
	applied      map[int64]bool
	replaceAt    int
	replaceCalls int
	pending      []entity.RecallDocument
	pendingErr   error
	saveErr      error
	saved        []entity.RecallVector
}

func (s *recallIndexStoreStub) ListDirtyRecallChunkSources(context.Context, int) ([]entity.RecallSource, error) {
	if s.onListSource != nil {
		s.onListSource()
	}
	return s.sources, s.sourceErr
}

func (s *recallIndexStoreStub) ReplaceRecallDocuments(_ context.Context, source entity.RecallSource, _ []entity.RecallDocument) (bool, error) {
	s.replaceCalls++
	if s.replaceAt == s.replaceCalls {
		return false, errors.New("replace private detail")
	}
	return s.applied[source.ID], nil
}

func (s *recallIndexStoreStub) ListPendingRecallChunkVectors(context.Context, string, int, int) ([]entity.RecallDocument, error) {
	return s.pending, s.pendingErr
}

func (*recallIndexStoreStub) LoadRecallChunkMessages(context.Context, entity.RecallSource) ([]entity.RecallChunkMessage, error) {
	return nil, nil
}

func (*recallIndexStoreStub) ActivateRecallChunks(context.Context, string, int) (bool, error) {
	return false, nil
}

func (*recallIndexStoreStub) ActiveRecallGeneration(context.Context) (int, error) {
	return entity.RecallIndexLegacy, nil
}

func (*recallIndexStoreStub) LatestRecallVectorDimensions(context.Context, string) (int, error) {
	return 0, nil
}

func (*recallIndexStoreStub) PruneLegacyRecallIndex(context.Context, string) (bool, error) {
	return false, nil
}

func (s *recallIndexStoreStub) SaveRecallVectors(_ context.Context, vectors []entity.RecallVector) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.saved = append(s.saved, vectors...)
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
