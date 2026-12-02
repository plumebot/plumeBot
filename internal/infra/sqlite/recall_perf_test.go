package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"plumebot/internal/domain/entity"
)

func explainQueryPlanDetails(t *testing.T, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN 失败: %v\nSQL: %s", err, query)
	}
	defer rows.Close()

	var lines []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("读取 EXPLAIN QUERY PLAN 失败: %v", err)
		}
		lines = append(lines, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("遍历 EXPLAIN QUERY PLAN 失败: %v", err)
	}
	return strings.Join(lines, "\n")
}

func TestRecallQueryPlansAvoidMultiIndexOrAndUseCoveringIndexes(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	vecBlob := encodeFloat32Vector([]float32{1, 0, 0})

	cases := []struct {
		name      string
		query     string
		args      []any
		mustHave  []string
		forbidAll []string
	}{
		{
			name:  "sqlListPendingRecallChunkVectors",
			query: sqlListPendingRecallChunkVectors,
			args:  []any{"model-v1", 0, 0, 24},
			mustHave: []string{
				"COVERING INDEX idx_recall_documents_gen2",
				"COVERING INDEX idx_recall_vectors_ready",
				"SCAN m",
			},
			forbidAll: []string{"MULTI-INDEX OR", "USE TEMP B-TREE", "AUTOMATIC COVERING INDEX"},
		},
		{
			name:  "sqlActivateRecallChunks",
			query: sqlActivateRecallChunks,
			args:  []any{"model-v1", 0, 0},
			mustHave: []string{
				"COVERING INDEX idx_recall_documents_gen2",
				"COVERING INDEX idx_recall_vectors_ready",
				"COVERING INDEX idx_conversation_summary_version",
			},
			forbidAll: []string{"MULTI-INDEX OR", "AUTOMATIC COVERING INDEX"},
		},
		{
			name:  "sqlRecallVectorWithDimensions",
			query: sqlRecallVectorWithDimensions,
			args:  []any{"model-v1", `["g1"]`, 3, nil, nil, nil, nil, nil, nil, 2, vecBlob, 0.45, 0.45, 24},
			mustHave: []string{
				"idx_recall_documents_session_time",
			},
			forbidAll: []string{"MULTI-INDEX OR"},
		},
		{
			name:  "sqlRecallCoverageWithVectors",
			query: sqlRecallCoverageWithVectors,
			args:  []any{`["g1"]`, "model-v1", 3, nil, nil},
			mustHave: []string{
				"idx_recall_documents_session_time",
				"COVERING INDEX idx_recall_vectors_ready",
			},
			forbidAll: []string{"MULTI-INDEX OR", "SCAN m"},
		},
		{
			name:  "sqlListDirtyRecallChunkSources",
			query: sqlListDirtyRecallChunkSources,
			args:  []any{32},
			mustHave: []string{
				"idx_recall_chunk_dirty",
				"COVERING INDEX idx_conversation_summary_version",
			},
			forbidAll: []string{"MULTI-INDEX OR"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := explainQueryPlanDetails(t, store.db, tc.query, tc.args...)
			for _, want := range tc.mustHave {
				if !strings.Contains(plan, want) {
					t.Errorf("执行计划缺少预期索引 %q:\n%s", want, plan)
				}
			}
			for _, bad := range tc.forbidAll {
				if strings.Contains(plan, bad) {
					t.Errorf("执行计划不应出现 %q:\n%s", bad, plan)
				}
			}
		})
	}
}

func TestMigration011AndPruneLegacyRecallIndexShrinksDatabase(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "plumebot.db")

	// 1. 构造升级前（001～010）存量二代库：含 400 条原始消息与摘要、一代派生索引及大向量 BLOB、二代分块及废弃模型向量。
	rawDB, err := sql.Open("sqlite", "file:"+dbPath+"?_busy_timeout=5000&_journal_mode=WAL&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.ExecContext(ctx, sqlCreateSchemaMigrations); err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	preMigrations := []string{
		"001_initial_schema.sql",
		"002_group_mgmt.sql",
		"003_admin_user.sql",
		"004_memory_recall.sql",
		"005_recall_chunks.sql",
		"006_plugin_schedules.sql",
		"007_agent_platform.sql",
		"008_platform_configs.sql",
		"009_agents_and_llm.sql",
		"010_summary_fused.sql",
	}
	for _, name := range preMigrations {
		b, err := schemaFS.ReadFile("migrations/" + name)
		if err != nil {
			rawDB.Close()
			t.Fatal(err)
		}
		if _, err := rawDB.ExecContext(ctx, string(b)); err != nil {
			rawDB.Close()
			t.Fatalf("执行前置迁移 %s 失败: %v", name, err)
		}
		if _, err := rawDB.ExecContext(ctx, `INSERT INTO schema_migrations(version) VALUES (?)`, name); err != nil {
			rawDB.Close()
			t.Fatal(err)
		}
	}

	const (
		totalMessages  = 400
		totalSummaries = 10
		totalChunks    = 40
		vectorDims     = 1536
	)
	vec := make([]float32, vectorDims)
	vec[0] = 1
	vecBlob := encodeFloat32Vector(vec)

	tx, err := rawDB.BeginTx(ctx, nil)
	if err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	for i := 1; i <= totalMessages; i++ {
		ts := int64(1700000000 + i)
		msgID := fmt.Sprintf("msg-%d", i)
		body := fmt.Sprintf("第 %d 条群聊历史消息正文用于验证一代派生索引清理与空间回收", i)
		parts := fmt.Sprintf(`[{"type":"text","text":%q}]`, body)
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO messages(id, message_id, group_id, user_id, parts, timestamp, message_type, session_key, content_version) VALUES (?, ?, 'g1', 'u1', ?, ?, 'group', 'g1', 1)`,
			i, msgID, parts, ts); err != nil {
			tx.Rollback()
			rawDB.Close()
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO recall_documents(id, session_key, source_kind, source_id, segment_no, source_version, content, content_hash, event_from, event_to) VALUES (?, 'g1', 'message', ?, 0, 1, ?, 'h1', ?, ?)`,
			i, i, body, ts, ts); err != nil {
			tx.Rollback()
			rawDB.Close()
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO recall_fts(rowid, content) VALUES (?, ?)`, i, body); err != nil {
			tx.Rollback()
			rawDB.Close()
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO recall_document_messages(document_id, message_row_id, source_version, position, from_rune, to_rune) VALUES (?, ?, 1, 0, 0, 10)`,
			i, i); err != nil {
			tx.Rollback()
			rawDB.Close()
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO recall_indexed_sources(source_kind, source_id, source_version, indexed_at) VALUES ('message', ?, 1, ?)`,
			i, ts); err != nil {
			tx.Rollback()
			rawDB.Close()
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO recall_vectors(document_id, model_key, content_version, dimensions, vector) VALUES (?, 'model-current', 1, ?, ?)`,
			i, vectorDims, vecBlob); err != nil {
			tx.Rollback()
			rawDB.Close()
			t.Fatal(err)
		}
	}
	for s := 1; s <= totalSummaries; s++ {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO conversation_summary(id, chat_id, seq, text, keywords, decisions, created_at, event_from, event_to, content_version, is_fused) VALUES (?, 'g1', ?, '历史摘要正文', '[]', '[]', 1700001000, 1700000001, 1700000100, 1, 0)`,
			s, s); err != nil {
			tx.Rollback()
			rawDB.Close()
			t.Fatal(err)
		}
		docID := 1000 + s
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO recall_documents(id, session_key, source_kind, source_id, segment_no, source_version, content, content_hash, event_from, event_to) VALUES (?, 'g1', 'summary', ?, 0, 1, '历史摘要正文', 'hs', 1700000001, 1700000100)`,
			docID, s); err != nil {
			tx.Rollback()
			rawDB.Close()
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO recall_indexed_sources(source_kind, source_id, source_version, indexed_at) VALUES ('summary', ?, 1, 1700001000)`, s); err != nil {
			tx.Rollback()
			rawDB.Close()
			t.Fatal(err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE recall_chunk_buckets SET indexed_revision = revision`); err != nil {
		tx.Rollback()
		rawDB.Close()
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE recall_index_state SET active_generation = 2 WHERE id = 1`); err != nil {
		tx.Rollback()
		rawDB.Close()
		t.Fatal(err)
	}
	for c := 1; c <= totalChunks; c++ {
		docID := 2000 + c
		msgID := c
		ts := int64(1700000000 + msgID)
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO recall_documents(id, session_key, source_kind, source_id, segment_no, source_version, content, content_hash, event_from, event_to) VALUES (?, 'g1', 'message_chunk', ?, 0, 1, '二代分块正文', 'hc', ?, ?)`,
			docID, c, ts, ts); err != nil {
			tx.Rollback()
			rawDB.Close()
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO recall_chunk_fts(rowid, content) VALUES (?, '二代分块正文')`, docID); err != nil {
			tx.Rollback()
			rawDB.Close()
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO recall_document_messages(document_id, message_row_id, source_version, position, from_rune, to_rune) VALUES (?, ?, 1, 0, 0, 6)`,
			docID, msgID); err != nil {
			tx.Rollback()
			rawDB.Close()
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO recall_vectors(document_id, model_key, content_version, dimensions, vector) VALUES (?, 'model-current', 1, ?, ?)`,
			docID, vectorDims, vecBlob); err != nil {
			tx.Rollback()
			rawDB.Close()
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO recall_vectors(document_id, model_key, content_version, dimensions, vector) VALUES (?, 'model-abandoned', 1, ?, ?)`,
			docID, vectorDims, vecBlob); err != nil {
			tx.Rollback()
			rawDB.Close()
			t.Fatal(err)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO recall_fts(rowid, content) VALUES (9999, '历史孤儿 FTS 条目')`); err != nil {
		tx.Rollback()
		rawDB.Close()
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO recall_document_messages(document_id, message_row_id, source_version, position, from_rune, to_rune) VALUES (9999, 1, 1, 0, 0, 4)`); err != nil {
		tx.Rollback()
		rawDB.Close()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	if _, err := rawDB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	infoBefore, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	sizeBefore := infoBefore.Size()

	// 2. 执行 Open 触发 011 迁移与启动自动空间回收。
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open 升级失败: %v", err)
	}
	defer store.Close()

	gen, err := store.ActiveRecallGeneration(ctx)
	if err != nil || gen != entity.RecallIndexChunks {
		t.Fatalf("ActiveRecallGeneration=%d err=%v, want %d", gen, err, entity.RecallIndexChunks)
	}
	dims, err := store.LatestRecallVectorDimensions(ctx, "model-current")
	if err != nil || dims != vectorDims {
		t.Fatalf("LatestRecallVectorDimensions=%d err=%v, want %d", dims, err, vectorDims)
	}
	if unknownDims, err := store.LatestRecallVectorDimensions(ctx, "model-missing"); err != nil || unknownDims != 0 {
		t.Fatalf("未知模型维数应为 0: dims=%d err=%v", unknownDims, err)
	}

	var legacyDocs, legacySources, legacyFTS, orphanSpans int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recall_documents WHERE source_kind IN ('message', 'summary')`).Scan(&legacyDocs); err != nil || legacyDocs != 0 {
		t.Fatalf("011 迁移后不应残留一代文档: count=%d err=%v", legacyDocs, err)
	}
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recall_indexed_sources WHERE source_kind IN ('message', 'summary')`).Scan(&legacySources); err != nil || legacySources != 0 {
		t.Fatalf("011 迁移后不应残留一代来源状态: count=%d err=%v", legacySources, err)
	}
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recall_fts`).Scan(&legacyFTS); err != nil || legacyFTS != 0 {
		t.Fatalf("011 迁移后不应残留一代 FTS 条目（含孤儿）: count=%d err=%v", legacyFTS, err)
	}
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recall_document_messages WHERE NOT EXISTS (SELECT 1 FROM recall_documents d WHERE d.id = recall_document_messages.document_id)`).Scan(&orphanSpans); err != nil || orphanSpans != 0 {
		t.Fatalf("011 迁移后不应残留孤儿 span: count=%d err=%v", orphanSpans, err)
	}

	infoAfterOpen, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	sizeAfterOpen := infoAfterOpen.Size()
	if sizeAfterOpen >= sizeBefore/2 {
		t.Fatalf("011 迁移及启动 VACUUM 后体积应显著缩小: before=%d afterOpen=%d", sizeBefore, sizeAfterOpen)
	}

	// 3. 追加足量废弃模型向量并调用 PruneLegacyRecallIndex，验证跨模型向量清理、物理瘦身与幂等性。
	tx2, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for c := 1; c <= totalChunks; c++ {
		docID := 2000 + c
		for k := 1; k <= 5; k++ {
			if _, err := tx2.ExecContext(ctx,
				`INSERT INTO recall_vectors(document_id, model_key, content_version, dimensions, vector) VALUES (?, ?, 1, ?, ?)`,
				docID, fmt.Sprintf("model-old-%d", k), vectorDims, vecBlob); err != nil {
				tx2.Rollback()
				t.Fatal(err)
			}
		}
	}
	if _, err := tx2.ExecContext(ctx,
		`INSERT INTO recall_vectors(document_id, model_key, content_version, dimensions, vector) VALUES (?, 'model-partial', 1, ?, ?)`,
		2001, vectorDims, vecBlob); err != nil {
		tx2.Rollback()
		t.Fatal(err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, sqlTruncateWAL); err != nil {
		t.Fatal(err)
	}
	infoBeforePrune, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	// 验证目标模型尚无向量或仅部分构建完成时，不得误删既有模型向量。
	for _, unreadyModel := range []string{"model-missing", "model-partial"} {
		reclaimedUnready, err := store.PruneLegacyRecallIndex(ctx, unreadyModel)
		if err != nil || reclaimedUnready {
			t.Fatalf("目标模型 %s 未就绪时不应清理既有模型向量: reclaimed=%v err=%v", unreadyModel, reclaimedUnready, err)
		}
	}
	var currentBeforePrune, oldBeforePrune int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recall_vectors WHERE model_key='model-current'`).Scan(&currentBeforePrune); err != nil || currentBeforePrune != totalChunks {
		t.Fatalf("未就绪模型保护期应保留 model-current 向量: count=%d err=%v", currentBeforePrune, err)
	}
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recall_vectors WHERE model_key LIKE 'model-old-%'`).Scan(&oldBeforePrune); err != nil || oldBeforePrune != totalChunks*5 {
		t.Fatalf("未就绪模型保护期应保留历史模型向量: count=%d err=%v", oldBeforePrune, err)
	}

	reclaimed, err := store.PruneLegacyRecallIndex(ctx, "model-current")
	if err != nil || !reclaimed {
		t.Fatalf("PruneLegacyRecallIndex 应回收废弃模型向量: reclaimed=%v err=%v", reclaimed, err)
	}
	infoAfterPrune, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if infoAfterPrune.Size() >= infoBeforePrune.Size() {
		t.Fatalf("清理废弃模型向量后体积应进一步缩小: beforePrune=%d afterPrune=%d", infoBeforePrune.Size(), infoAfterPrune.Size())
	}

	var keptVectors, abandonedVectors, rawMsgCount, rawSummaryCount int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recall_vectors WHERE model_key='model-current'`).Scan(&keptVectors); err != nil || keptVectors != totalChunks {
		t.Fatalf("当前模型二代向量应完整保留: count=%d err=%v", keptVectors, err)
	}
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recall_vectors WHERE model_key<>'model-current'`).Scan(&abandonedVectors); err != nil || abandonedVectors != 0 {
		t.Fatalf("废弃模型向量应已清空: count=%d err=%v", abandonedVectors, err)
	}
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages`).Scan(&rawMsgCount); err != nil || rawMsgCount != totalMessages {
		t.Fatalf("原始消息表不得受损: count=%d err=%v", rawMsgCount, err)
	}
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM conversation_summary`).Scan(&rawSummaryCount); err != nil || rawSummaryCount != totalSummaries {
		t.Fatalf("原始摘要表不得受损: count=%d err=%v", rawSummaryCount, err)
	}

	reclaimedAgain, err := store.PruneLegacyRecallIndex(ctx, "model-current")
	if err != nil || reclaimedAgain {
		t.Fatalf("重复调用 PruneLegacyRecallIndex 应幂等返回 false: reclaimed=%v err=%v", reclaimedAgain, err)
	}

	// 4. 验证 active_generation = 1 时不提前删除一代数据。
	fresh, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if err := fresh.SaveMessage(ctx, "g1", entity.Message{
		MessageID: "gen1-keep", GroupID: "g1", UserID: "u1", MessageType: "group", Timestamp: 100,
		Parts: chunkFixtureParts("一代保留消息"),
	}); err != nil {
		t.Fatal(err)
	}
	sources, err := fresh.ListDirtyRecallSources(ctx, 10)
	if err != nil || len(sources) != 1 {
		t.Fatalf("读取一代来源失败: %+v / %v", sources, err)
	}
	if err := replaceTestRecallDocument(ctx, fresh, sources[0], "一代保留消息", 100, 100); err != nil {
		t.Fatal(err)
	}
	prunedGen1, err := fresh.PruneLegacyRecallIndex(ctx, "model-current")
	if err != nil || prunedGen1 {
		t.Fatalf("一代激活期不应执行清理: pruned=%v err=%v", prunedGen1, err)
	}
	var gen1Remain int
	if err := fresh.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recall_documents WHERE source_kind='message'`).Scan(&gen1Remain); err != nil || gen1Remain != 1 {
		t.Fatalf("一代激活期旧文档必须保留: count=%d err=%v", gen1Remain, err)
	}
}
