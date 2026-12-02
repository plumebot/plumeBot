package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

const minVacuumFreelistPages = 256

func (s *Storage) ListDirtyRecallChunkSources(ctx context.Context, limit int) ([]entity.RecallSource, error) {
	rows, err := s.db.QueryContext(ctx, sqlListDirtyRecallChunkSources, max(1, min(limit, 256)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []entity.RecallSource
	for rows.Next() {
		var source entity.RecallSource
		var body, keywords, decisions string
		var from, to *int64
		if err := rows.Scan(&source.Kind, &source.ID, &source.SessionKey, &source.Version, &source.BucketStart,
			&source.UnknownMessageID, &body, &keywords, &decisions, &from, &to); err != nil {
			return nil, err
		}
		if source.Kind == entity.RecallSourceSummaryChunk {
			summary := entity.Summary{ChatID: source.SessionKey, Text: body, EventFrom: from, EventTo: to}
			if err := json.Unmarshal([]byte(keywords), &summary.Keywords); err != nil {
				return nil, fmt.Errorf("读取召回摘要关键词: %w", err)
			}
			if err := json.Unmarshal([]byte(decisions), &summary.Decisions); err != nil {
				return nil, fmt.Errorf("读取召回摘要决定: %w", err)
			}
			source.Summary = &summary
		}
		out = append(out, source)
	}
	return out, rows.Err()
}

func (s *Storage) LoadRecallChunkMessages(ctx context.Context, source entity.RecallSource) ([]entity.RecallChunkMessage, error) {
	if source.Kind != entity.RecallSourceMessageChunk || source.SessionKey == "" {
		return nil, errors.New("无效的召回消息桶")
	}
	var rows *sql.Rows
	var err error
	if source.UnknownMessageID != 0 {
		rows, err = s.db.QueryContext(ctx, sqlRecallUnknownChunkMessage, source.SessionKey, source.UnknownMessageID)
	} else {
		rows, err = s.db.QueryContext(ctx, sqlRecallChunkMessages, source.SessionKey,
			max(1, source.BucketStart-entity.RecallChunkGapSeconds), source.BucketStart+entity.RecallBucketSeconds)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []entity.RecallChunkMessage
	for rows.Next() {
		var row entity.RecallChunkMessage
		var parts string
		m := &row.Message
		if err := rows.Scan(&row.ID, &row.Version, &m.MessageID, &m.GroupID, &m.UserID,
			&parts, &m.Timestamp, &m.MessageType); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(parts), &m.Parts); err != nil {
			return nil, fmt.Errorf("读取召回消息分段: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Storage) ActiveRecallGeneration(ctx context.Context) (int, error) {
	var generation int
	err := s.db.QueryRowContext(ctx, sqlActiveRecallGeneration).Scan(&generation)
	return generation, err
}

func (s *Storage) LatestRecallVectorDimensions(ctx context.Context, modelKey string) (int, error) {
	modelKey = strings.TrimSpace(modelKey)
	if modelKey == "" {
		return 0, nil
	}
	var dims int
	err := s.db.QueryRowContext(ctx, sqlLatestRecallChunkDimensions, modelKey).Scan(&dims)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return dims, err
}

func (s *Storage) ActivateRecallChunks(ctx context.Context, modelKey string, dimensions int) (bool, error) {
	generation, err := s.ActiveRecallGeneration(ctx)
	if err != nil || generation == entity.RecallIndexChunks {
		return false, err
	}
	result, err := s.db.ExecContext(ctx, sqlActivateRecallChunks, modelKey, dimensions, dimensions)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// PruneLegacyRecallIndex 在二代分块索引已激活后清理废弃派生索引与历史模型向量，并按阈值回收物理磁盘空间。
func (s *Storage) PruneLegacyRecallIndex(ctx context.Context, keepModelKey string) (bool, error) {
	generation, err := s.ActiveRecallGeneration(ctx)
	if err != nil || generation != entity.RecallIndexChunks {
		return false, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var currentGen int
	if err := tx.QueryRowContext(ctx, sqlActiveRecallGeneration).Scan(&currentGen); err != nil {
		return false, err
	}
	if currentGen != entity.RecallIndexChunks {
		return false, nil
	}

	var deleted int64
	for _, stmt := range [...]string{
		sqlPruneLegacyRecallFTS,
		sqlPruneLegacyRecallSpans,
		sqlPruneLegacyRecallVectors,
		sqlPruneLegacyRecallDocuments,
		sqlPruneLegacyRecallSources,
		sqlPruneOrphanRecallSpans,
		sqlPruneStaleRecallVectors,
	} {
		res, err := tx.ExecContext(ctx, stmt)
		if err != nil {
			return false, err
		}
		if n, err := res.RowsAffected(); err == nil {
			deleted += n
		}
	}

	if keepModelKey = strings.TrimSpace(keepModelKey); keepModelKey != "" {
		res, err := tx.ExecContext(ctx, sqlPruneAbandonedModelVectors, keepModelKey)
		if err != nil {
			return false, err
		}
		if n, err := res.RowsAffected(); err == nil {
			deleted += n
		}
	}

	if deleted > 0 {
		if _, err := tx.ExecContext(ctx, sqlOptimizeRecallFTS); err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, sqlOptimizeRecallChunkFTS); err != nil {
			return false, err
		}
	}

	if err := tx.Commit(); err != nil {
		return false, err
	}

	compacted, err := s.compactIfNeeded(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return deleted > 0, err
		}
		logger.From(ctx).Warn("SQLite 在线空间紧缩跳过，留待后续或重启回收", logger.Err(err))
		return deleted > 0, nil
	}
	return deleted > 0 || compacted, nil
}

func (s *Storage) compactIfNeeded(ctx context.Context) (bool, error) {
	var freelist int64
	if err := s.db.QueryRowContext(ctx, sqlFreelistCount).Scan(&freelist); err != nil {
		return false, err
	}
	if freelist < minVacuumFreelistPages {
		return false, nil
	}
	if _, err := s.db.ExecContext(ctx, sqlVacuum); err != nil {
		return false, err
	}
	if _, err := s.db.ExecContext(ctx, sqlTruncateWAL); err != nil {
		return false, err
	}
	logger.From(ctx).Info("SQLite 存储空间已紧缩回收", logger.I64("freelist_pages", freelist))
	return true, nil
}

// 同一写事务内认领版本并替换派生块，未改动的块沿用既有向量。
func (s *Storage) replaceRecallChunkBucket(ctx context.Context, source entity.RecallSource, docs []entity.RecallDocument) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	claim, err := tx.ExecContext(ctx, sqlClaimRecallChunkBucket, source.ID, source.SessionKey, source.Version)
	if err != nil {
		return false, err
	}
	if n, err := claim.RowsAffected(); err != nil || n != 1 {
		return false, err
	}
	existing, err := readExistingRecallChunks(ctx, tx, source)
	if err != nil {
		return false, err
	}
	for _, doc := range docs {
		if doc.Kind != source.Kind || doc.SourceID != source.ID || doc.SessionKey != source.SessionKey || doc.Version != source.Version || len(doc.MessageSpans) == 0 {
			return false, errors.New("召回消息块与来源不匹配")
		}
		old, exists := existing[doc.SegmentNo]
		delete(existing, doc.SegmentNo)
		var id int64
		if exists && old.ContentHash == doc.ContentHash && old.Text == doc.Text && sameRecallTime(old.EventFrom, doc.EventFrom) && sameRecallTime(old.EventTo, doc.EventTo) {
			id = old.ID
			if _, err := tx.ExecContext(ctx, sqlDeleteRecallChunkSpans, id); err != nil {
				return false, err
			}
		} else {
			if exists {
				if err := deleteRecallChunk(ctx, tx, old.ID); err != nil {
					return false, err
				}
			}
			id, err = insertRecallDocument(ctx, tx, doc)
			if err != nil {
				return false, err
			}
		}
		if err := insertRecallChunkSpans(ctx, tx, id, doc); err != nil {
			return false, err
		}
	}
	for _, old := range existing {
		if err := deleteRecallChunk(ctx, tx, old.ID); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func readExistingRecallChunks(ctx context.Context, tx *sql.Tx, source entity.RecallSource) (map[int]entity.RecallDocument, error) {
	rows, err := tx.QueryContext(ctx, sqlExistingRecallChunkDocuments, source.ID, source.SessionKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int]entity.RecallDocument)
	for rows.Next() {
		var doc entity.RecallDocument
		if err := rows.Scan(&doc.ID, &doc.SegmentNo, &doc.ContentHash, &doc.Text, &doc.EventFrom, &doc.EventTo); err != nil {
			return nil, err
		}
		out[doc.SegmentNo] = doc
	}
	return out, rows.Err()
}

func sameRecallTime(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func deleteRecallChunk(ctx context.Context, tx *sql.Tx, id int64) error {
	for _, stmt := range [...]string{sqlDeleteRecallChunkFTS, sqlDeleteRecallChunkSpans, sqlDeleteRecallChunkVector, sqlDeleteRecallChunkDocument} {
		if _, err := tx.ExecContext(ctx, stmt, id); err != nil {
			return err
		}
	}
	return nil
}

func insertRecallChunkSpans(ctx context.Context, tx *sql.Tx, id int64, doc entity.RecallDocument) error {
	limit := len([]rune(doc.Text))
	end := 0
	for pos, span := range doc.MessageSpans {
		if span.FromRune < end || span.FromRune >= span.ToRune || span.ToRune > limit {
			return errors.New("召回消息块正文范围无效")
		}
		end = span.ToRune
		res, err := tx.ExecContext(ctx, sqlInsertRecallChunkSpan, id, pos, span.FromRune, span.ToRune, span.MessageID, doc.SessionKey, span.Version)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return errors.New("召回消息块来源版本或会话已变化")
		}
	}
	return nil
}

func (s *Storage) loadRecallChunkContext(ctx context.Context, doc entity.RecallDocument, maxMessages int) ([]entity.RecallMessage, error) {
	rows, err := s.db.QueryContext(ctx, sqlLoadRecallChunkSpans, doc.ID, doc.SessionKey, doc.Version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	text := []rune(doc.Text)
	var out []entity.RecallMessage
	end := 0
	for rows.Next() {
		var msg entity.RecallMessage
		var from, to int
		if err := rows.Scan(&from, &to, &msg.ID, &msg.Timestamp, &msg.UserID); err != nil {
			return nil, err
		}
		if from < end || from >= to || to > len(text) {
			return nil, errors.New("召回消息块正文范围无效")
		}
		end = to
		msg.Text = string(text[from:to])
		out = append(out, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, sql.ErrNoRows
	}
	if maxMessages > 0 && len(out) > maxMessages {
		out = out[len(out)-maxMessages:]
	}
	return out, nil
}
