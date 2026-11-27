package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plumebot/internal/domain/entity"
	"plumebot/internal/service/memory"
)

// 只用于确定性离线对照，不模拟真实 embedding 的质量或耗时。
type recallFixtureEmbedder struct{}

func (recallFixtureEmbedder) ModelKey() string { return "fixture-v1" }
func (recallFixtureEmbedder) Dimensions() int  { return 3 }
func (recallFixtureEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, 0, len(texts))
	for _, text := range texts {
		switch {
		case text == "团建集合地点":
			out = append(out, []float32{1, 1, 0})
		case strings.Contains(text, "集合") && strings.Contains(text, "北门"):
			out = append(out, []float32{1, 1, 0})
		case strings.Contains(text, "集合"):
			out = append(out, []float32{1, 0, 0})
		case strings.Contains(text, "北门"):
			out = append(out, []float32{0, 1, 0})
		default:
			out = append(out, []float32{0, 0, 1})
		}
	}
	return out, nil
}

func TestRecallChunkUpgradePreservesSourcesAndRestoresCrossMessageEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	embedder := recallFixtureEmbedder{}
	dir := t.TempDir()
	seedRecallGenerationOne(t, ctx, dir, embedder)
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	scope := entity.RecallScope{SessionKeys: []string{"private:123"}}
	coverage, err := store.RecallCoverage(ctx, scope, entity.RecallQuery{}, embedder.ModelKey(), embedder.Dimensions())
	if err != nil || coverage.IndexGeneration != entity.RecallIndexLegacy || !coverage.HasReadyVectors {
		t.Fatalf("升级时旧向量仍须可用: %+v / %v", coverage, err)
	}
	if switched, err := store.ActivateRecallChunks(ctx, embedder.ModelKey(), embedder.Dimensions()); err != nil || switched {
		t.Fatalf("不能提前发布: switched=%v err=%v", switched, err)
	}

	threshold := 0.95
	svc := memory.NewRecallService(store, embedder, memory.RecallConfig{VectorEnabled: true, MinSimilarity: &threshold})
	query := entity.RecallQuery{Text: "团建集合地点"}
	session := entity.Session{UserID: "123"}
	started := time.Now()
	oldResult, err := svc.Recall(ctx, session, query)
	oldLatency := time.Since(started)
	if err != nil || oldResult.Diagnostics.IndexGeneration != 1 || oldResult.Diagnostics.Status != entity.RecallStatusEmpty {
		t.Fatalf("合成基线中单条切块不应通过双线索阈值: %+v / %v", oldResult, err)
	}

	indexer := memory.NewRecallIndexer(store, embedder)
	indexer.Start(ctx)
	defer indexer.Close()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for coverage.IndexGeneration != entity.RecallIndexChunks {
		select {
		case <-ctx.Done():
			t.Fatal("后台未在时限内切到新版")
		case <-ticker.C:
			coverage, err = store.RecallCoverage(ctx, scope, query, embedder.ModelKey(), embedder.Dimensions())
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := indexer.Close(); err != nil {
		t.Fatal(err)
	}
	started = time.Now()
	result, err := svc.Recall(ctx, session, query)
	newLatency := time.Since(started)
	if err != nil || result.Diagnostics.Mode != entity.RecallModeVector || result.Diagnostics.IndexGeneration != 2 ||
		result.Diagnostics.KeywordCandidates != 0 || len(result.Items) != 1 || result.Items[0].Kind != entity.RecallSourceMessageChunk {
		t.Fatalf("新版应仅从授权的向量块召回: %+v / %v", result, err)
	}
	msgs := result.Items[0].Messages
	if len(msgs) != 2 || msgs[0].Text != "团建在哪里集合？" || msgs[1].Text != "北门。" || msgs[1].UserID != "bot" {
		t.Fatalf("跨桶问答映射不完整: %+v", msgs)
	}
	t.Logf("固定 1 条可答样例：Top3 证据 v1=0/1 v2=1/1；同次本地单查询 v1=%s v2=%s（含 SQLite 与假 embedding，不代表生产耗时）", oldLatency, newLatency)
	miss, err := svc.Recall(ctx, session, entity.RecallQuery{Text: "雪山天气怎样"})
	if err != nil || miss.Diagnostics.Status != entity.RecallStatusEmpty || len(miss.Items) != 0 {
		t.Fatalf("无答案样例不应误命中: %+v / %v", miss, err)
	}
	lexical, err := store.SearchRecallLexical(ctx, scope, entity.RecallQuery{Text: "北门"}, 10)
	if err != nil || len(lexical) != 1 || lexical[0].Document.Kind != entity.RecallSourceMessageChunk {
		t.Fatalf("短词读取不得混入旧代: %+v / %v", lexical, err)
	}
	lexical, err = store.SearchRecallLexical(ctx, scope, entity.RecallQuery{Text: "团建在哪里集合"}, 10)
	if err != nil || len(lexical) == 0 || lexical[0].Document.Kind != entity.RecallSourceMessageChunk {
		t.Fatalf("新版 FTS 不可查: %+v / %v", lexical, err)
	}
	pinned, err := store.SearchRecallLexical(ctx, scope, entity.RecallQuery{Text: "北门", IndexGeneration: entity.RecallIndexLegacy}, 10)
	if err != nil || len(pinned) != 1 || pinned[0].Document.Kind != entity.RecallSourceMessage {
		t.Fatalf("升级中已锁定的查询须仍能读旧代: %+v / %v", pinned, err)
	}
	from := int64(600)
	limited, err := svc.Recall(ctx, session, entity.RecallQuery{Text: query.Text, From: &from})
	if err != nil || len(limited.Items) != 0 || !limited.Partial {
		t.Fatalf("跨过查询时间边界的整块不得返回: %+v / %v", limited, err)
	}

	stale, err := store.SearchRecallLexical(ctx, scope, entity.RecallQuery{Text: "北门"}, 5)
	if err != nil || len(stale) != 1 {
		t.Fatalf("缺少更新前的候选: %+v / %v", stale, err)
	}
	if err := store.UpdateMessageParts(ctx, "q", chunkFixtureParts("团建集合改时间")); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.LoadRecallContext(ctx, scope, stale, entity.RecallQuery{IndexGeneration: 2})
	if err != nil || len(loaded) != 0 {
		t.Fatalf("前缀原文变更后旧候选必须立即失效: %+v / %v", loaded, err)
	}
	dirty, err := store.ListDirtyRecallChunkSources(ctx, 10)
	if err != nil || len(dirty) != 2 || dirty[0].BucketStart != 0 || dirty[1].BucketStart != 600 {
		t.Fatalf("跨桶变更须同时重建两桶: %+v / %v", dirty, err)
	}
}

func TestRecallChunkVectorPublicationWaitsAndReusesUnchangedChunk(t *testing.T) {
	ctx := context.Background()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const session = "private:123"
	const model = "fixture"
	write := func(id, text string, stamp int64) {
		t.Helper()
		if err := store.SaveMessage(ctx, session, entity.Message{MessageID: id, UserID: "123", MessageType: "private", Timestamp: stamp, Parts: chunkFixtureParts(text)}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() (entity.RecallSource, []entity.RecallChunkMessage) {
		t.Helper()
		sources, err := store.ListDirtyRecallChunkSources(ctx, 10)
		if err != nil || len(sources) != 1 {
			t.Fatalf("待处理桶不符: %+v / %v", sources, err)
		}
		rows, err := store.LoadRecallChunkMessages(ctx, sources[0])
		if err != nil {
			t.Fatal(err)
		}
		return sources[0], rows
	}
	doc := func(source entity.RecallSource, row entity.RecallChunkMessage, segment int) entity.RecallDocument {
		text := row.Message.PlainText()
		stamp := row.Message.Timestamp
		return entity.RecallDocument{Kind: source.Kind, SourceID: source.ID, SegmentNo: segment, SessionKey: source.SessionKey,
			Version: source.Version, Text: text, ContentHash: "hash:" + text, EventFrom: &stamp, EventTo: &stamp,
			MessageSpans: []entity.RecallMessageSpan{{MessageID: row.ID, Version: row.Version, ToRune: len([]rune(text))}}}
	}
	apply := func(source entity.RecallSource, docs ...entity.RecallDocument) {
		t.Helper()
		if applied, err := store.ReplaceRecallDocuments(ctx, source, docs); err != nil || !applied {
			t.Fatalf("替换桶失败: %v / %v", applied, err)
		}
	}
	pending := func() []entity.RecallDocument {
		t.Helper()
		docs, err := store.ListPendingRecallChunkVectors(ctx, model, 2, 10)
		if err != nil {
			t.Fatal(err)
		}
		return docs
	}
	save := func(d entity.RecallDocument) {
		t.Helper()
		if err := store.SaveRecallVectors(ctx, []entity.RecallVector{
			{DocumentID: d.ID, ContentVersion: d.Version, ModelKey: model, Values: []float32{1, 0}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	activate := func(dim int, want bool) {
		t.Helper()
		if switched, err := store.ActivateRecallChunks(ctx, model, dim); err != nil || switched != want {
			t.Fatalf("dim=%d 切换=%v，want %v / %v", dim, switched, want, err)
		}
	}

	write("first", "完整旧块", 20)
	first, rows := read()
	apply(first, doc(first, rows[0], 0))
	activate(2, false) // 文本已就绪但尚无向量
	old := pending()[0]
	save(old)
	activate(3, false) // 必须匹配模型返回的实际维数

	write("second", "新增不同块", 170)
	if applied, err := store.ReplaceRecallDocuments(ctx, first, []entity.RecallDocument{doc(first, rows[0], 0)}); err != nil || applied {
		t.Fatalf("旧版本不能覆盖已变更的桶: %v / %v", applied, err)
	}
	next, rows := read()
	apply(next, doc(next, rows[0], 0), doc(next, rows[1], 1))
	docs := pending()
	if len(docs) != 1 || docs[0].Text != "新增不同块" || docs[0].ID == old.ID {
		t.Fatalf("应该只重新向量化变更的块: %+v", docs)
	}
	save(docs[0])
	activate(2, true)
	activate(2, false) // 唯一一次成功切换

	if err := store.UpdateMessageParts(ctx, "first", chunkFixtureParts("更正后的块")); err != nil {
		t.Fatal(err)
	}
	changed, rows := read()
	apply(changed, doc(changed, rows[0], 0), doc(changed, rows[1], 1))
	save(old) // 模拟旧 embedding 请求比更正操作晚返回。
	var leaked int
	if err := store.db.QueryRowContext(ctx, `SELECT count(*) FROM recall_vectors WHERE document_id=?`, old.ID).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("已替换文档不能被写入孤立向量: %d / %v", leaked, err)
	}
}

func chunkFixtureParts(text string) []entity.ContentPart {
	return []entity.ContentPart{{Type: entity.PartTypeText, Text: text}}
}

func seedRecallGenerationOne(t *testing.T, ctx context.Context, dir string, embedder recallFixtureEmbedder) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "plumebot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, sqlCreateSchemaMigrations); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"001_initial_schema.sql", "002_group_mgmt.sql", "003_admin_user.sql", "004_memory_recall.sql"} {
		b, err := schemaFS.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, string(b)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, "INSERT INTO schema_migrations(version) VALUES (?)", name); err != nil {
			t.Fatal(err)
		}
	}
	store := &Storage{db: db}
	for _, m := range []struct {
		id, session, user, text string
		stamp                   int64
	}{
		{"q", "private:123", "123", "团建在哪里集合？", 598},
		{"self:a", "private:123", "bot", "北门。", 607},
		{"other", "private:456", "456", "另一个会话的集合点也是北门", 607},
		{"self:unknown", "", "bot", "未知归属私聊不能被索引", 1},
	} {
		if err := store.SaveMessage(ctx, m.session, entity.Message{MessageID: m.id, UserID: m.user, Timestamp: m.stamp,
			MessageType: "private", Parts: chunkFixtureParts(m.text)}); err != nil {
			t.Fatal(err)
		}
	}
	sources, err := store.ListDirtyRecallSources(ctx, 10)
	if err != nil || len(sources) != 3 {
		t.Fatalf("旧索引来源约束错误: %+v / %v", sources, err)
	}
	for _, s := range sources {
		if err := replaceTestRecallDocument(ctx, store, s, s.Message.PlainText(), s.Message.Timestamp, s.Message.Timestamp); err != nil {
			t.Fatal(err)
		}
	}
	docs, err := store.ListPendingRecallVectors(ctx, embedder.ModelKey(), 3, 10)
	if err != nil || len(docs) != 3 {
		t.Fatalf("旧向量测试夹具不完整: %+v / %v", docs, err)
	}
	for _, doc := range docs {
		vectors, _ := embedder.Embed(ctx, []string{doc.Text})
		if _, err := db.ExecContext(ctx, `INSERT INTO recall_vectors(document_id, model_key, content_version, dimensions, vector) VALUES (?, ?, ?, ?, ?)`,
			doc.ID, embedder.ModelKey(), doc.Version, len(vectors[0]), encodeFloat32Vector(vectors[0])); err != nil {
			t.Fatal(err)
		}
	}
}
