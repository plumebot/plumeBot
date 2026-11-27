package sqlite

import (
	"context"
	"testing"

	"plumebot/internal/domain/entity"
)

func TestRecallCoverageVectorReadinessMatchesScopeTimeVersionAndModel(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	for _, item := range []struct {
		id, group string
		timestamp int64
	}{
		{"current", "g1", 100}, {"old", "g1", 20}, {"other", "g2", 100},
		{"old-dirty", "g1", 20}, {"other-dirty", "g2", 100},
	} {
		msg := entity.Message{MessageID: item.id, GroupID: item.group, UserID: "7", MessageType: "group", Timestamp: item.timestamp,
			Parts: []entity.ContentPart{{Type: entity.PartTypeText, Text: item.id}}}
		if err := store.SaveMessage(ctx, item.group, msg); err != nil {
			t.Fatal(err)
		}
	}
	sources, err := store.ListDirtyRecallSources(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range sources {
		if source.Message.MessageID == "old-dirty" || source.Message.MessageID == "other-dirty" {
			continue
		}
		if err := replaceTestRecallDocument(ctx, store, source, source.Message.MessageID, source.Message.Timestamp, source.Message.Timestamp); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := store.ListPendingRecallVectors(ctx, "model-a", 2, 20)
	if err != nil || len(pending) != 3 {
		t.Fatalf("建立测试文档失败: pending=%d err=%v", len(pending), err)
	}
	byText := make(map[string]entity.RecallDocument)
	for _, doc := range pending {
		byText[doc.Text] = doc
	}
	save := func(doc entity.RecallDocument) {
		t.Helper()
		if err := store.SaveRecallVectors(ctx, []entity.RecallVector{{DocumentID: doc.ID, ContentVersion: doc.Version, ModelKey: "model-a", Values: []float32{1, 0}}}); err != nil {
			t.Fatal(err)
		}
	}
	save(byText["old"])
	save(byText["other"])
	from, to := int64(90), int64(110)
	scope := entity.RecallScope{SessionKeys: []string{"g1"}}
	query := entity.RecallQuery{From: &from, To: &to}
	check := func(name string, scope entity.RecallScope, query entity.RecallQuery, key string, dims int, wantIndexing, wantReady bool) {
		t.Helper()
		got, err := store.RecallCoverage(ctx, scope, query, key, dims)
		if err != nil || got.Indexing != wantIndexing || got.HasReadyVectors != wantReady {
			t.Fatalf("%s: coverage=%+v err=%v, want indexing=%v ready=%v", name, got, err, wantIndexing, wantReady)
		}
	}
	check("范围和时间外向量不算就绪", scope, query, "model-a", 2, true, false)
	save(byText["current"])
	check("已就绪、范围外旧记录待建不影响", scope, query, "model-a", 2, false, true)
	check("维数未知", scope, query, "model-a", 0, false, true)
	check("模型隔离", scope, query, "model-b", 2, true, false)
	check("维数隔离", scope, query, "model-a", 3, true, false)
	check("关键词模式不计算向量", scope, query, "", 0, false, false)
	check("无权限会话", entity.RecallScope{SessionKeys: []string{"g3"}}, query, "model-a", 2, false, false)
	lateFrom, lateTo := int64(110), int64(200)
	check("时间范围无符合内容", scope, entity.RecallQuery{From: &lateFrom, To: &lateTo}, "model-a", 2, false, false)
	start, end := int64(100), int64(101)
	check("左闭", scope, entity.RecallQuery{From: &start, To: &end}, "model-a", 2, false, true)
	end = 100
	check("右开", scope, entity.RecallQuery{To: &end, From: &from}, "model-a", 2, false, false)

	newMsg := entity.Message{MessageID: "current-dirty", GroupID: "g1", UserID: "7", MessageType: "group", Timestamp: 105,
		Parts: []entity.ContentPart{{Type: entity.PartTypeText, Text: "current-dirty"}}}
	if err := store.SaveMessage(ctx, "g1", newMsg); err != nil {
		t.Fatal(err)
	}
	check("可用向量与待建记录并存", scope, query, "model-a", 2, true, true)
	if err := store.UpdateMessageParts(ctx, "current", []entity.ContentPart{{Type: entity.PartTypeText, Text: "updated"}}); err != nil {
		t.Fatal(err)
	}
	check("源版本变化后旧向量不能视为就绪", scope, query, "model-a", 2, true, false)
	got, err := store.SearchRecallVectors(ctx, scope, query, []float32{1, 0}, "model-a", 10)
	if err != nil || len(got) != 0 {
		t.Fatalf("旧版本向量不能参与检索: got=%+v err=%v", got, err)
	}
}

func TestRecallVectorCoverageSummaryTimeAndStableTieOrder(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	from, to := int64(100), int64(120)
	for seq := int64(1); seq <= 2; seq++ {
		if err := store.SaveSummary(ctx, entity.Summary{ChatID: "g1", Seq: seq, Text: "synthetic", EventFrom: &from, EventTo: &to}); err != nil {
			t.Fatal(err)
		}
	}
	scope := entity.RecallScope{SessionKeys: []string{"g1"}}
	outsideFrom, outsideTo := int64(200), int64(300)
	outside := entity.RecallQuery{From: &outsideFrom, To: &outsideTo}
	coverage, err := store.RecallCoverage(ctx, scope, outside, "model-a", 2)
	if err != nil || coverage.Indexing || coverage.HasReadyVectors {
		t.Fatalf("时间范围外的未索引摘要不应被判为待建: %+v err=%v", coverage, err)
	}
	sources, err := store.ListDirtyRecallSources(ctx, 10)
	if err != nil || len(sources) != 2 {
		t.Fatalf("读取摘要来源: sources=%d err=%v", len(sources), err)
	}
	for _, source := range sources {
		if err := replaceTestRecallDocument(ctx, store, source, source.Summary.Text, from, to); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := store.ListPendingRecallVectors(ctx, "model-a", 2, 10)
	if err != nil || len(pending) != 2 {
		t.Fatalf("读取待建向量: pending=%d err=%v", len(pending), err)
	}
	vectors := make([]entity.RecallVector, 0, 2)
	for _, doc := range pending {
		vectors = append(vectors, entity.RecallVector{DocumentID: doc.ID, ContentVersion: doc.Version, ModelKey: "model-a", Values: []float32{1, 0}})
	}
	if err := store.SaveRecallVectors(ctx, vectors); err != nil {
		t.Fatal(err)
	}
	upper := int64(121)
	query := entity.RecallQuery{From: &from, To: &upper}
	coverage, err = store.RecallCoverage(ctx, scope, query, "model-a", 2)
	if err != nil || coverage.Indexing || !coverage.HasReadyVectors {
		t.Fatalf("摘要向量应可查: %+v err=%v", coverage, err)
	}
	got, err := store.SearchRecallVectors(ctx, scope, query, []float32{1, 0}, "model-a", 10)
	if err != nil || len(got) != 2 || got[0].Document.ID >= got[1].Document.ID {
		t.Fatalf("相同距离应按文档 ID 稳定排序: got=%+v err=%v", got, err)
	}
	crossingUpper := int64(110)
	coverage, err = store.RecallCoverage(ctx, scope, entity.RecallQuery{From: &from, To: &crossingUpper}, "model-a", 2)
	if err != nil || coverage.HasReadyVectors || !coverage.BoundaryExcluded {
		t.Fatalf("跨界摘要不应算作可查向量: %+v err=%v", coverage, err)
	}
}
