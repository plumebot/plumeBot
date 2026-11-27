package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"plumebot/internal/domain/entity"
)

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

func (s *Storage) ActivateRecallChunks(ctx context.Context, modelKey string, dimensions int) (bool, error) {
	var generation int
	if err := s.db.QueryRowContext(ctx, sqlActiveRecallGeneration).Scan(&generation); err != nil || generation == entity.RecallIndexChunks {
		return false, err
	}
	result, err := s.db.ExecContext(ctx, sqlActivateRecallChunks, modelKey, dimensions, dimensions)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// replaceRecallChunkBucket 在同一写事务里认领快照版本、原子替换派生块。
// 新消息只改动尾块时，前面未改动的块沿用向量，不重复调用 embedding。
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
