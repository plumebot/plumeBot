-- 第二代召回索引。保留原始数据及第一代派生索引，后台完成后才切换读取。
CREATE TABLE recall_index_state (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    active_generation INTEGER NOT NULL CHECK (active_generation IN (1, 2))
);
INSERT INTO recall_index_state(id, active_generation) VALUES (1, 1);

CREATE TABLE recall_chunk_buckets (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_key TEXT NOT NULL,
    bucket_start INTEGER NOT NULL,
    unknown_message_id INTEGER NOT NULL DEFAULT 0,
    revision INTEGER NOT NULL DEFAULT 1,
    indexed_revision INTEGER NOT NULL DEFAULT 0,
    UNIQUE(session_key, bucket_start, unknown_message_id)
);
CREATE INDEX idx_recall_chunk_dirty ON recall_chunk_buckets(id) WHERE indexed_revision < revision;
CREATE VIRTUAL TABLE recall_chunk_fts USING fts5(content, tokenize='trigram');

-- 600 秒固定桶，只用于限制重建范围。桶尾 120 秒参与下一桶的首块。
INSERT INTO recall_chunk_buckets(session_key, bucket_start, unknown_message_id)
SELECT DISTINCT session_key,
       CASE WHEN timestamp > 0 THEN timestamp - timestamp % 600 ELSE 0 END,
       CASE WHEN timestamp <= 0 THEN id ELSE 0 END
FROM messages WHERE session_key <> '';

CREATE TRIGGER recall_bucket_message_insert AFTER INSERT ON messages BEGIN
    INSERT INTO recall_chunk_buckets(session_key, bucket_start, unknown_message_id)
    SELECT NEW.session_key,
           CASE WHEN NEW.timestamp > 0 THEN NEW.timestamp - NEW.timestamp % 600 + step ELSE 0 END,
           CASE WHEN NEW.timestamp <= 0 THEN NEW.id ELSE 0 END
    FROM (SELECT 0 AS step UNION ALL SELECT 600)
    WHERE NEW.session_key <> '' AND (step = 0 OR (NEW.timestamp > 0 AND NEW.timestamp % 600 >= 480))
    ON CONFLICT(session_key, bucket_start, unknown_message_id) DO UPDATE SET revision = revision + 1;
END;

CREATE TRIGGER recall_bucket_message_update
AFTER UPDATE OF parts, content_version, session_key, timestamp, user_id, message_type ON messages BEGIN
    INSERT INTO recall_chunk_buckets(session_key, bucket_start, unknown_message_id)
    SELECT DISTINCT m.session_key,
           CASE WHEN m.ts > 0 THEN m.ts - m.ts % 600 + step ELSE 0 END,
           CASE WHEN m.ts <= 0 THEN m.id ELSE 0 END
    FROM (SELECT OLD.session_key AS session_key, OLD.timestamp AS ts, OLD.id AS id
          UNION ALL SELECT NEW.session_key, NEW.timestamp, NEW.id) m
    CROSS JOIN (SELECT 0 AS step UNION ALL SELECT 600)
    WHERE m.session_key <> '' AND (step = 0 OR (m.ts > 0 AND m.ts % 600 >= 480))
    ON CONFLICT(session_key, bucket_start, unknown_message_id) DO UPDATE SET revision = revision + 1;
END;

CREATE TRIGGER recall_bucket_message_delete AFTER DELETE ON messages BEGIN
    INSERT INTO recall_chunk_buckets(session_key, bucket_start, unknown_message_id)
    SELECT OLD.session_key,
           CASE WHEN OLD.timestamp > 0 THEN OLD.timestamp - OLD.timestamp % 600 + step ELSE 0 END,
           CASE WHEN OLD.timestamp <= 0 THEN OLD.id ELSE 0 END
    FROM (SELECT 0 AS step UNION ALL SELECT 600)
    WHERE OLD.session_key <> '' AND (step = 0 OR (OLD.timestamp > 0 AND OLD.timestamp % 600 >= 480))
    ON CONFLICT(session_key, bucket_start, unknown_message_id) DO UPDATE SET revision = revision + 1;
END;

-- 不依赖后台完成刷新才撤下过期正文；同块任意来源失效即排除整块。
CREATE VIEW recall_valid_documents AS
SELECT d.*, CASE WHEN d.source_kind IN ('message', 'summary') THEN 1 ELSE 2 END AS index_generation
FROM recall_documents d
WHERE (d.source_kind = 'message' AND EXISTS (
           SELECT 1 FROM messages m WHERE m.id = d.source_id AND m.session_key = d.session_key AND m.content_version = d.source_version))
   OR (d.source_kind IN ('summary', 'summary_chunk') AND EXISTS (
           SELECT 1 FROM conversation_summary s WHERE s.id = d.source_id AND s.chat_id = d.session_key AND s.content_version = d.source_version))
   OR (d.source_kind = 'message_chunk'
       AND EXISTS (SELECT 1 FROM recall_document_messages r WHERE r.document_id = d.id)
       AND NOT EXISTS (
           SELECT 1 FROM recall_document_messages r LEFT JOIN messages m ON m.id = r.message_row_id
           WHERE r.document_id = d.id
             AND (m.id IS NULL OR m.session_key <> d.session_key OR m.content_version <> r.source_version
                  OR (m.timestamp > 0 AND (d.event_from IS NULL OR d.event_to IS NULL))
                  OR (d.event_from IS NOT NULL AND d.event_to IS NOT NULL
                      AND (m.timestamp <= 0 OR m.timestamp < d.event_from OR m.timestamp > d.event_to)))));
