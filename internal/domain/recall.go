package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// Embedder 将文本映射到向量空间，ModelKey 不含密钥用于区分模型版本。
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	ModelKey() string
	// Dimensions 返回向量维数，0 表示尚未知。
	Dimensions() int
}

// MemoryRecaller 提供历史记忆召回能力。
type MemoryRecaller interface {
	Recall(ctx context.Context, session entity.Session, query entity.RecallQuery) (entity.RecallResult, error)
}

// GroupMemberReader 返回当前事件所在群的成员列表。
type GroupMemberReader interface {
	ListCurrentMembers(ctx context.Context) ([]string, error)
}

// RecallStore 提供召回检索所需的存储查询接口。
type RecallStore interface {
	SearchRecallLexical(ctx context.Context, scope entity.RecallScope, query entity.RecallQuery, limit int) ([]entity.RecallCandidate, error)
	SearchRecallVectors(ctx context.Context, scope entity.RecallScope, query entity.RecallQuery, vector []float32, modelKey string, limit int) ([]entity.RecallCandidate, error)
	LoadRecallContext(ctx context.Context, scope entity.RecallScope, candidates []entity.RecallCandidate, query entity.RecallQuery) ([]entity.RecallCandidate, error)
	RecallCoverage(ctx context.Context, scope entity.RecallScope, query entity.RecallQuery, modelKey string, dimensions int) (entity.RecallCoverage, error)
}

// RecallIndexStore 提供后台召回索引构建所需的存储接口。
type RecallIndexStore interface {
	ListDirtyRecallChunkSources(ctx context.Context, limit int) ([]entity.RecallSource, error)
	LoadRecallChunkMessages(ctx context.Context, source entity.RecallSource) ([]entity.RecallChunkMessage, error)
	ReplaceRecallDocuments(ctx context.Context, source entity.RecallSource, docs []entity.RecallDocument) (bool, error)
	ListPendingRecallChunkVectors(ctx context.Context, modelKey string, dimensions int, limit int) ([]entity.RecallDocument, error)
	SaveRecallVectors(ctx context.Context, vectors []entity.RecallVector) error
	ActivateRecallChunks(ctx context.Context, modelKey string, dimensions int) (bool, error)
	ActiveRecallGeneration(ctx context.Context) (int, error)
	LatestRecallVectorDimensions(ctx context.Context, modelKey string) (int, error)
	PruneLegacyRecallIndex(ctx context.Context, keepModelKey string) (bool, error)
}

type recallCallObserverContextKey struct{}

// WithRecallCallObserver 注入召回终态观察者，回调需支持并发调用。
func WithRecallCallObserver(ctx context.Context, observer func(entity.RecallDiagnostics)) context.Context {
	return context.WithValue(ctx, recallCallObserverContextKey{}, observer)
}

func RecallCallObserverFrom(ctx context.Context) (func(entity.RecallDiagnostics), bool) {
	observer, ok := ctx.Value(recallCallObserverContextKey{}).(func(entity.RecallDiagnostics))
	return observer, ok && observer != nil
}

type groupMemberReaderContextKey struct{}

func WithGroupMemberReader(ctx context.Context, reader GroupMemberReader) context.Context {
	return context.WithValue(ctx, groupMemberReaderContextKey{}, reader)
}

func GroupMemberReaderFrom(ctx context.Context) (GroupMemberReader, bool) {
	reader, ok := ctx.Value(groupMemberReaderContextKey{}).(GroupMemberReader)
	return reader, ok
}
