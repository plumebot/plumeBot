-- 重写召回有效文档视图消除 MULTI-INDEX OR、建立无 BLOB 覆盖索引并清理存量二代库的一代废弃派生数据

DELETE FROM recall_fts
WHERE (SELECT active_generation FROM recall_index_state WHERE id = 1) = 2;

DELETE FROM recall_document_messages
WHERE (SELECT active_generation FROM recall_index_state WHERE id = 1) = 2
  AND document_id IN (SELECT id FROM recall_documents WHERE source_kind IN ('message', 'summary'));

DELETE FROM recall_vectors
WHERE (SELECT active_generation FROM recall_index_state WHERE id = 1) = 2
  AND document_id IN (SELECT id FROM recall_documents WHERE source_kind IN ('message', 'summary'));

DELETE FROM recall_documents
WHERE (SELECT active_generation FROM recall_index_state WHERE id = 1) = 2
  AND source_kind IN ('message', 'summary');

DELETE FROM recall_indexed_sources
WHERE (SELECT active_generation FROM recall_index_state WHERE id = 1) = 2
  AND source_kind IN ('message', 'summary');

DELETE FROM recall_document_messages
WHERE NOT EXISTS (
    SELECT 1 FROM recall_documents d
    WHERE d.id = recall_document_messages.document_id
);

DELETE FROM recall_vectors
WHERE NOT EXISTS (
    SELECT 1 FROM recall_documents d
    WHERE d.id = recall_vectors.document_id
      AND d.source_version = recall_vectors.content_version
);

INSERT INTO recall_fts(recall_fts) VALUES('optimize');
INSERT INTO recall_chunk_fts(recall_chunk_fts) VALUES('optimize');

DROP VIEW IF EXISTS recall_valid_documents;
CREATE VIEW recall_valid_documents AS
SELECT d.*, CASE WHEN d.source_kind IN ('message', 'summary') THEN 1 ELSE 2 END AS index_generation
FROM recall_documents d
WHERE CASE d.source_kind
    WHEN 'message' THEN EXISTS (
        SELECT 1 FROM messages m WHERE m.id = d.source_id AND m.session_key = d.session_key AND m.content_version = d.source_version)
    WHEN 'summary' THEN EXISTS (
        SELECT 1 FROM conversation_summary s WHERE s.id = d.source_id AND s.chat_id = d.session_key AND s.content_version = d.source_version)
    WHEN 'summary_chunk' THEN EXISTS (
        SELECT 1 FROM conversation_summary s WHERE s.id = d.source_id AND s.chat_id = d.session_key AND s.content_version = d.source_version)
    WHEN 'message_chunk' THEN EXISTS (SELECT 1 FROM recall_document_messages r WHERE r.document_id = d.id)
        AND NOT EXISTS (
            SELECT 1 FROM recall_document_messages r LEFT JOIN messages m ON m.id = r.message_row_id
            WHERE r.document_id = d.id
              AND (m.id IS NULL OR m.session_key <> d.session_key OR m.content_version <> r.source_version
                   OR (m.timestamp > 0 AND (d.event_from IS NULL OR d.event_to IS NULL))
                   OR (d.event_from IS NOT NULL AND d.event_to IS NOT NULL
                       AND (m.timestamp <= 0 OR m.timestamp < d.event_from OR m.timestamp > d.event_to))))
    ELSE 0
END;

CREATE INDEX IF NOT EXISTS idx_recall_documents_gen2
    ON recall_documents(id, source_version, source_kind)
    WHERE source_kind IN ('message_chunk', 'summary_chunk');

CREATE UNIQUE INDEX IF NOT EXISTS idx_recall_vectors_ready
    ON recall_vectors(model_key, document_id, content_version, dimensions, (length(vector)));

CREATE INDEX IF NOT EXISTS idx_conversation_summary_version
    ON conversation_summary(id, content_version);
