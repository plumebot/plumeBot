package memory

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
)

type countingRecallEmbedder struct {
	calls int
	recallEmbedderStub
}

func (e *countingRecallEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	e.calls++
	return e.recallEmbedderStub.Embed(ctx, texts)
}

func TestRecallDiagnosticsExclusiveBranches(t *testing.T) {
	one := entity.RecallCandidate{Document: entity.RecallDocument{ID: 1, Kind: entity.RecallSourceSummary, Text: "历史"}}
	secretErr := errors.New("provider private body")
	ready := entity.RecallCoverage{HasReadyVectors: true}
	tests := []struct {
		name          string
		store         *recallStoreStub
		embedder      *countingRecallEmbedder
		vectorEnabled bool
		wantMode      entity.RecallMode
		wantStatus    entity.RecallStatus
		wantReason    string
		wantErr       bool
		wantPartial   bool
		wantIssues    []string
		wantKeywords  int
		wantVectors   int
		wantItems     int
		lexicalCalls  int
		vectorCalls   int
		embedCalls    int
	}{
		{name: "关键词不调用向量客户端", store: &recallStoreStub{lexical: []entity.RecallCandidate{one}, vectors: []entity.RecallCandidate{one}}, embedder: &countingRecallEmbedder{recallEmbedderStub: recallEmbedderStub{vector: []float32{1}}}, wantMode: entity.RecallModeKeyword, wantStatus: entity.RecallStatusHit, wantKeywords: 1, wantItems: 1, lexicalCalls: 1},
		{name: "纯向量命中", store: &recallStoreStub{coverage: ready, lexical: []entity.RecallCandidate{one}, vectors: []entity.RecallCandidate{one}}, embedder: &countingRecallEmbedder{recallEmbedderStub: recallEmbedderStub{vector: []float32{1, 0}}}, vectorEnabled: true, wantMode: entity.RecallModeVector, wantStatus: entity.RecallStatusHit, wantVectors: 1, wantItems: 1, vectorCalls: 1, embedCalls: 1},
		{name: "纯向量无匹配不回退", store: &recallStoreStub{coverage: ready, lexical: []entity.RecallCandidate{one}}, embedder: &countingRecallEmbedder{recallEmbedderStub: recallEmbedderStub{vector: []float32{1}}}, vectorEnabled: true, wantMode: entity.RecallModeVector, wantStatus: entity.RecallStatusEmpty, wantReason: "no_candidates", vectorCalls: 1, embedCalls: 1},
		{name: "空库不误判未就绪", store: &recallStoreStub{}, embedder: &countingRecallEmbedder{recallEmbedderStub: recallEmbedderStub{vector: []float32{1}}}, vectorEnabled: true, wantMode: entity.RecallModeVector, wantStatus: entity.RecallStatusEmpty, wantReason: "no_candidates", vectorCalls: 1, embedCalls: 1},
		{name: "索引尚未就绪", store: &recallStoreStub{coverage: entity.RecallCoverage{Indexing: true}, lexical: []entity.RecallCandidate{one}}, embedder: &countingRecallEmbedder{recallEmbedderStub: recallEmbedderStub{vector: []float32{1}}}, vectorEnabled: true, wantMode: entity.RecallModeVector, wantStatus: entity.RecallStatusUnavailable, wantReason: "index_not_ready", wantErr: true, wantPartial: true, wantIssues: []string{"indexing"}, embedCalls: 1},
		{name: "部分索引就绪仍可查询", store: &recallStoreStub{coverage: entity.RecallCoverage{Indexing: true, HasReadyVectors: true}, vectors: []entity.RecallCandidate{one}}, embedder: &countingRecallEmbedder{recallEmbedderStub: recallEmbedderStub{vector: []float32{1}}}, vectorEnabled: true, wantMode: entity.RecallModeVector, wantStatus: entity.RecallStatusHit, wantPartial: true, wantIssues: []string{"indexing"}, wantVectors: 1, wantItems: 1, vectorCalls: 1, embedCalls: 1},
		{name: "向量客户端未初始化", store: &recallStoreStub{lexical: []entity.RecallCandidate{one}}, vectorEnabled: true, wantMode: entity.RecallModeVector, wantStatus: entity.RecallStatusUnavailable, wantReason: "embedding_not_initialized", wantErr: true},
		{name: "embedding 失败", store: &recallStoreStub{lexical: []entity.RecallCandidate{one}}, embedder: &countingRecallEmbedder{recallEmbedderStub: recallEmbedderStub{err: secretErr}}, vectorEnabled: true, wantMode: entity.RecallModeVector, wantStatus: entity.RecallStatusUnavailable, wantReason: "embedding_failed", wantErr: true, embedCalls: 1},
		{name: "embedding 超时", store: &recallStoreStub{}, embedder: &countingRecallEmbedder{recallEmbedderStub: recallEmbedderStub{err: fmt.Errorf("包装: %w", context.DeadlineExceeded)}}, vectorEnabled: true, wantMode: entity.RecallModeVector, wantStatus: entity.RecallStatusUnavailable, wantReason: "embedding_timeout", wantErr: true, embedCalls: 1},
		{name: "embedding 取消", store: &recallStoreStub{}, embedder: &countingRecallEmbedder{recallEmbedderStub: recallEmbedderStub{err: context.Canceled}}, vectorEnabled: true, wantMode: entity.RecallModeVector, wantStatus: entity.RecallStatusUnavailable, wantReason: "embedding_canceled", wantErr: true, embedCalls: 1},
		{name: "无效向量", store: &recallStoreStub{}, embedder: &countingRecallEmbedder{recallEmbedderStub: recallEmbedderStub{vector: []float32{0}}}, vectorEnabled: true, wantMode: entity.RecallModeVector, wantStatus: entity.RecallStatusUnavailable, wantReason: "invalid_vector", wantErr: true, embedCalls: 1},
		{name: "向量失败即使有部分候选仍不可用", store: &recallStoreStub{coverage: ready, lexical: []entity.RecallCandidate{one}, vectors: []entity.RecallCandidate{one}, vectorErr: secretErr}, embedder: &countingRecallEmbedder{recallEmbedderStub: recallEmbedderStub{vector: []float32{1}}}, vectorEnabled: true, wantMode: entity.RecallModeVector, wantStatus: entity.RecallStatusUnavailable, wantReason: "vector_search_failed", wantErr: true, wantVectors: 1, vectorCalls: 1, embedCalls: 1},
		{name: "向量查询超时", store: &recallStoreStub{coverage: ready, vectorErr: fmt.Errorf("包装: %w", context.DeadlineExceeded)}, embedder: &countingRecallEmbedder{recallEmbedderStub: recallEmbedderStub{vector: []float32{1}}}, vectorEnabled: true, wantMode: entity.RecallModeVector, wantStatus: entity.RecallStatusUnavailable, wantReason: "vector_search_timeout", wantErr: true, vectorCalls: 1, embedCalls: 1},
		{name: "向量查询取消", store: &recallStoreStub{coverage: ready, vectorErr: context.Canceled}, embedder: &countingRecallEmbedder{recallEmbedderStub: recallEmbedderStub{vector: []float32{1}}}, vectorEnabled: true, wantMode: entity.RecallModeVector, wantStatus: entity.RecallStatusUnavailable, wantReason: "vector_search_canceled", wantErr: true, vectorCalls: 1, embedCalls: 1},
		{name: "覆盖查询失败不回退", store: &recallStoreStub{coverageErr: secretErr}, embedder: &countingRecallEmbedder{recallEmbedderStub: recallEmbedderStub{vector: []float32{1}}}, vectorEnabled: true, wantMode: entity.RecallModeVector, wantStatus: entity.RecallStatusUnavailable, wantReason: "coverage_failed", wantErr: true, embedCalls: 1},
		{name: "关键词失败保留候选计数", store: &recallStoreStub{lexical: []entity.RecallCandidate{one}, lexicalErr: secretErr}, wantMode: entity.RecallModeKeyword, wantStatus: entity.RecallStatusUnavailable, wantReason: "keyword_failed", wantErr: true, wantKeywords: 1, lexicalCalls: 1},
		{name: "向量上下文失败", store: &recallStoreStub{coverage: ready, vectors: []entity.RecallCandidate{one}, loadErr: secretErr}, embedder: &countingRecallEmbedder{recallEmbedderStub: recallEmbedderStub{vector: []float32{1}}}, vectorEnabled: true, wantMode: entity.RecallModeVector, wantStatus: entity.RecallStatusUnavailable, wantReason: "context_failed", wantErr: true, wantVectors: 1, vectorCalls: 1, embedCalls: 1},
		{name: "关键词候选无展示上下文", store: &recallStoreStub{lexical: []entity.RecallCandidate{one}, loaded: []entity.RecallCandidate{}}, wantMode: entity.RecallModeKeyword, wantStatus: entity.RecallStatusEmpty, wantReason: "context_empty", wantKeywords: 1, lexicalCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var embedder domain.Embedder
			if tt.embedder != nil {
				embedder = tt.embedder
			}
			result, err := NewRecallService(tt.store, embedder, RecallConfig{VectorEnabled: tt.vectorEnabled}).Recall(context.Background(), entity.Session{UserID: "123"}, entity.RecallQuery{Text: "测试"})
			if (err != nil) != tt.wantErr {
				t.Fatalf("错误状态不匹配: %v", err)
			}
			d := result.Diagnostics
			if d.Mode != tt.wantMode || d.Status != tt.wantStatus || d.Reason != tt.wantReason || d.FallbackReason != "" || d.KeywordCandidates != tt.wantKeywords || d.VectorCandidates != tt.wantVectors || !reflect.DeepEqual(d.Issues, tt.wantIssues) {
				t.Fatalf("诊断不匹配: %+v", d)
			}
			if len(result.Items) != tt.wantItems || result.Partial != tt.wantPartial || tt.store.lexicalCalls != tt.lexicalCalls || tt.store.vectorCalls != tt.vectorCalls {
				t.Fatalf("业务结果或查询次数不匹配: items=%d partial=%v keyword=%d vector=%d", len(result.Items), result.Partial, tt.store.lexicalCalls, tt.store.vectorCalls)
			}
			if tt.embedder != nil && tt.embedder.calls != tt.embedCalls {
				t.Fatalf("embedding 调用数 = %d, want %d", tt.embedder.calls, tt.embedCalls)
			}
			if tt.vectorEnabled && tt.store.coverageModelKey != "" && tt.store.coverageDimensions != len(tt.embedder.vector) {
				t.Fatalf("覆盖查询应使用本次响应维数: %d", tt.store.coverageDimensions)
			}
		})
	}
}

func TestRecallDiagnosticsValidationAndCoverage(t *testing.T) {
	one := entity.RecallCandidate{Document: entity.RecallDocument{ID: 1, Kind: entity.RecallSourceSummary, Text: "历史"}}
	now, invalidEnd := int64(100), int64(99)
	invalidSimilarity := 2.0
	tests := []struct {
		name       string
		store      domain.RecallStore
		session    entity.Session
		query      entity.RecallQuery
		wantStatus entity.RecallStatus
		wantReason string
		wantErr    bool
	}{
		{name: "存储未配置", wantStatus: entity.RecallStatusUnavailable, wantReason: "store_unconfigured", wantErr: true},
		{name: "空查询", store: &recallStoreStub{}, session: entity.Session{UserID: "123"}, wantStatus: entity.RecallStatusSkipped, wantReason: "empty_query", wantErr: true},
		{name: "身份缺失", store: &recallStoreStub{}, query: entity.RecallQuery{Text: "测试"}, wantStatus: entity.RecallStatusSkipped, wantReason: "session_incomplete"},
		{name: "时间范围无效", store: &recallStoreStub{}, session: entity.Session{UserID: "123"}, query: entity.RecallQuery{Text: "测试", From: &now, To: &invalidEnd}, wantStatus: entity.RecallStatusSkipped, wantReason: "invalid_time_range", wantErr: true},
		{name: "相似度无效", store: &recallStoreStub{}, session: entity.Session{UserID: "123"}, query: entity.RecallQuery{Text: "测试", MinSimilarity: &invalidSimilarity}, wantStatus: entity.RecallStatusSkipped, wantReason: "invalid_min_similarity", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := NewRecallService(tt.store, nil, RecallConfig{VectorEnabled: true}).Recall(context.Background(), tt.session, tt.query)
			if (err != nil) != tt.wantErr || result.Diagnostics.Mode != entity.RecallModeNone || result.Diagnostics.Status != tt.wantStatus || result.Diagnostics.Reason != tt.wantReason {
				t.Fatalf("校验诊断不匹配: result=%+v err=%v", result, err)
			}
		})
	}
	store := &recallStoreStub{coverage: entity.RecallCoverage{Indexing: true, UnknownTime: true, BoundaryExcluded: true, HasReadyVectors: true}, vectors: []entity.RecallCandidate{one}, loadErr: errors.New("private")}
	result, err := NewRecallService(store, recallEmbedderStub{vector: []float32{1}}, RecallConfig{VectorEnabled: true}).Recall(context.Background(), entity.Session{GroupID: "group"}, entity.RecallQuery{Text: "测试", From: &now})
	if err == nil || result.Diagnostics.Mode != entity.RecallModeVector || result.Diagnostics.Reason != "context_failed" || !result.Partial || !reflect.DeepEqual(result.Diagnostics.Issues, []string{"scope_members_incomplete", "indexing", "unknown_time", "boundary_excluded"}) {
		t.Fatalf("错误路径应保留范围和索引诊断: result=%+v err=%v", result, err)
	}
	store = &recallStoreStub{coverage: entity.RecallCoverage{Indexing: true, UnknownTime: true, BoundaryExcluded: true}}
	result, err = NewRecallService(store, nil, RecallConfig{}).Recall(context.Background(), entity.Session{UserID: "123"}, entity.RecallQuery{Text: "测试"})
	if err != nil || !reflect.DeepEqual(result.Diagnostics.Issues, []string{"indexing"}) || !result.Partial {
		t.Fatalf("无时间筛选时不应报告时间过滤问题: result=%+v err=%v", result, err)
	}
}

func TestRecallMinSimilarityConfigurationAndQueryFloor(t *testing.T) {
	ptr := func(v float64) *float64 { return &v }
	tests := []struct {
		name                  string
		configured, requested *float64
		want                  float64
	}{
		{name: "默认", want: 0.45},
		{name: "非法配置", configured: ptr(2), want: 0.45},
		{name: "非数字配置", configured: ptr(math.NaN()), want: 0.45},
		{name: "无穷配置", configured: ptr(math.Inf(-1)), want: 0.45},
		{name: "允许零", configured: ptr(0), want: 0},
		{name: "允许最小值", configured: ptr(-1), want: -1},
		{name: "允许最大值", configured: ptr(1), want: 1},
		{name: "工具不许降低阈值", configured: ptr(0.6), requested: ptr(0.2), want: 0.6},
		{name: "工具可提高阈值", configured: ptr(0.6), requested: ptr(0.8), want: 0.8},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &recallStoreStub{}
			svc := NewRecallService(store, recallEmbedderStub{vector: []float32{1, 2, 3}}, RecallConfig{VectorEnabled: true, MinSimilarity: tt.configured})
			if tt.configured != nil { // 构造后修改调用方变量不应改变服务配置。
				*tt.configured = 0.99
			}
			_, err := svc.Recall(context.Background(), entity.Session{UserID: "123"}, entity.RecallQuery{Text: "测试", MinSimilarity: tt.requested})
			if err != nil || store.vectorQuery.MinSimilarity == nil || *store.vectorQuery.MinSimilarity != tt.want || store.coverageDimensions != 3 || store.coverageModelKey != "test-model" || store.lexicalCalls != 0 {
				t.Fatalf("阈值或实际维数错误: query=%+v dims=%d key=%q keyword=%d err=%v", store.vectorQuery, store.coverageDimensions, store.coverageModelKey, store.lexicalCalls, err)
			}
		})
	}
}
