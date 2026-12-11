package sqlite

const (
	sqlSaveMessage = `INSERT OR IGNORE INTO messages (message_id, group_id, user_id, parts, timestamp, message_type, session_key)
	 VALUES (?, ?, ?, ?, ?, ?, ?)`

	sqlGetMessages = `SELECT message_id, group_id, user_id, parts, timestamp, message_type
	 FROM messages WHERE session_key = ? ORDER BY timestamp DESC LIMIT ? OFFSET ?`

	sqlUpdateMessageParts = `UPDATE messages SET parts = ?, content_version = content_version + 1 WHERE message_id = ?`

	sqlSaveSummary = `INSERT INTO conversation_summary (chat_id, seq, text, keywords, decisions, created_at, event_from, event_to, is_fused)
	 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	 ON CONFLICT(chat_id, seq) DO UPDATE SET
	 text=excluded.text, keywords=excluded.keywords, decisions=excluded.decisions, created_at=excluded.created_at,
	 event_from=excluded.event_from, event_to=excluded.event_to, is_fused=excluded.is_fused,
	 content_version=conversation_summary.content_version+1`

	sqlListSummaries = `SELECT chat_id, seq, text, keywords, decisions, created_at, event_from, event_to, is_fused
	 FROM conversation_summary WHERE chat_id = ? ORDER BY seq DESC LIMIT ?`

	sqlUpsertGroupProfile = `INSERT INTO group_profile (group_id, culture, topics, active_hours, rules, atmosphere)
	 VALUES (?, ?, ?, ?, ?, ?)
	 ON CONFLICT(group_id) DO UPDATE SET
	 culture=excluded.culture, topics=excluded.topics, active_hours=excluded.active_hours,
	 rules=excluded.rules, atmosphere=excluded.atmosphere`

	sqlGetGroupProfile = `SELECT group_id, culture, topics, active_hours, rules, atmosphere
	 FROM group_profile WHERE group_id = ?`

	sqlAddJargon    = `INSERT OR IGNORE INTO group_jargon (group_id, jargon) VALUES (?, ?)`
	sqlListJargon   = `SELECT jargon FROM group_jargon WHERE group_id = ?`
	sqlDeleteJargon = `DELETE FROM group_jargon WHERE group_id = ? AND jargon = ?`

	sqlListConfirmedJargon = `SELECT jargon FROM group_jargon WHERE group_id = ? AND status = 'confirmed'`

	sqlConfirmJargon = `UPDATE group_jargon SET status = 'confirmed' WHERE group_id = ? AND jargon = ?`

	sqlAddMemberFact    = `INSERT OR IGNORE INTO member_facts (group_id, user_id, fact) VALUES (?, ?, ?)`
	sqlListMemberFacts  = `SELECT fact FROM member_facts WHERE group_id = ? AND user_id = ?`
	sqlDeleteMemberFact = `DELETE FROM member_facts WHERE group_id = ? AND user_id = ? AND fact = ?`

	sqlInsertPersona = `INSERT INTO persona (agent, name, system_prompt) VALUES (?, ?, ?)`
	sqlUpdatePersona = `UPDATE persona SET agent=?, name=?, system_prompt=? WHERE id=?`
	sqlGetPersona    = `SELECT id, agent, name, system_prompt FROM persona WHERE id = ?`

	sqlGetPersonaByAgent = `SELECT id, agent, name, system_prompt FROM persona WHERE agent = ?`

	sqlUpsertBotState = `INSERT INTO bot_state (group_id, state) VALUES (?, ?)
	 ON CONFLICT(group_id) DO UPDATE SET state=excluded.state`

	sqlGetBotState = `SELECT group_id, state FROM bot_state WHERE group_id = ?`

	sqlUpsertGroupConfig = `INSERT INTO group_config (group_id, mode, energy_max, energy_cost, energy_recover,
	 energy_threshold, cooldown_seconds, consecutive_limit, rest_seconds, quiet_hours_start, quiet_hours_end, short_message_chars,
	 group_mgmt_enabled)
	 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	 ON CONFLICT(group_id) DO UPDATE SET
	 mode=excluded.mode, energy_max=excluded.energy_max, energy_cost=excluded.energy_cost,
	 energy_recover=excluded.energy_recover, energy_threshold=excluded.energy_threshold,
	 cooldown_seconds=excluded.cooldown_seconds, consecutive_limit=excluded.consecutive_limit,
	 rest_seconds=excluded.rest_seconds, quiet_hours_start=excluded.quiet_hours_start,
	 quiet_hours_end=excluded.quiet_hours_end, short_message_chars=excluded.short_message_chars,
	 group_mgmt_enabled=excluded.group_mgmt_enabled`

	sqlGetGroupConfig = `SELECT group_id, mode, energy_max, energy_cost, energy_recover,
	 energy_threshold, cooldown_seconds, consecutive_limit, rest_seconds, quiet_hours_start, quiet_hours_end, short_message_chars,
	 group_mgmt_enabled
	 FROM group_config WHERE group_id = ?`

	sqlDeleteGroupConfig = `DELETE FROM group_config WHERE group_id = ?`

	sqlListPersonas = `SELECT id, agent, name, system_prompt FROM persona ORDER BY id`

	sqlUpsertPersona = `INSERT INTO persona (agent, name, system_prompt) VALUES (?, ?, ?)
	 ON CONFLICT(agent) DO UPDATE SET name=excluded.name, system_prompt=excluded.system_prompt`

	sqlListJargonWithStatus = `SELECT group_id, jargon, status FROM group_jargon WHERE group_id = ? ORDER BY id`

	sqlDeleteGroupProfile = `DELETE FROM group_profile WHERE group_id = ?`

	sqlGetAdminUserByName = `SELECT id, username, password_hash, created_at, updated_at FROM admin_user WHERE username = ?`

	sqlCreateAdminUser = `INSERT INTO admin_user (username, password_hash, created_at, updated_at) VALUES (?, ?, ?, ?)`

	sqlListAdminUsers = `SELECT id, username, password_hash, created_at, updated_at FROM admin_user ORDER BY id`

	sqlUpdateAdminUserPassword = `UPDATE admin_user SET password_hash = ?, updated_at = strftime('%s','now') WHERE username = ?`

	sqlListDirtyRecallChunkSources = `WITH dirty_summaries(id) AS MATERIALIZED (
 SELECT s.id FROM conversation_summary s INDEXED BY idx_conversation_summary_version
 WHERE NOT EXISTS (
  SELECT 1 FROM recall_indexed_sources i
  WHERE i.source_kind='summary_chunk' AND i.source_id=s.id AND i.source_version>=s.content_version
 )
 ORDER BY s.id LIMIT ?1
)
SELECT 'message_chunk', id, session_key, revision, bucket_start, unknown_message_id, '', '[]', '[]', NULL, NULL
FROM recall_chunk_buckets WHERE indexed_revision < revision
UNION ALL
SELECT 'summary_chunk', s.id, s.chat_id, s.content_version, 0, 0, s.text, s.keywords, s.decisions, s.event_from, s.event_to
FROM dirty_summaries d JOIN conversation_summary s ON s.id = d.id
ORDER BY 2, 1 LIMIT ?1`
	sqlRecallChunkMessages = `SELECT id, content_version, message_id, group_id, user_id, parts, timestamp, message_type
FROM messages WHERE session_key=? AND timestamp>=? AND timestamp<? ORDER BY timestamp,id`
	sqlRecallUnknownChunkMessage = `SELECT id, content_version, message_id, group_id, user_id, parts, timestamp, message_type
FROM messages WHERE session_key=? AND id=? AND timestamp<=0`
	sqlClaimRecallChunkBucket = `UPDATE recall_chunk_buckets SET indexed_revision=revision
WHERE id=? AND session_key=? AND revision=? AND indexed_revision<revision`
	sqlExistingRecallChunkDocuments = `SELECT id, segment_no, content_hash, content, event_from, event_to
FROM recall_documents WHERE source_kind='message_chunk' AND source_id=? AND session_key=?`
	sqlDeleteRecallChunkSpans       = `DELETE FROM recall_document_messages WHERE document_id=?`
	sqlDeleteRecallChunkFTS         = `DELETE FROM recall_chunk_fts WHERE rowid=?`
	sqlInsertRecallChunkFTS         = `INSERT INTO recall_chunk_fts(rowid, content) VALUES (?, ?)`
	sqlDeleteRecallChunkFTSBySource = `DELETE FROM recall_chunk_fts WHERE rowid IN (
 SELECT id FROM recall_documents WHERE source_kind=? AND source_id=?)`
	sqlActiveRecallGeneration    = `SELECT active_generation FROM recall_index_state WHERE id=1`
	sqlDeleteRecallChunkVector   = `DELETE FROM recall_vectors WHERE document_id=?`
	sqlDeleteRecallChunkDocument = `DELETE FROM recall_documents WHERE id=?`
	sqlInsertRecallChunkSpan     = `INSERT INTO recall_document_messages(document_id, message_row_id, source_version, position, from_rune, to_rune)
SELECT ?, id, content_version, ?, ?, ? FROM messages WHERE id=? AND session_key=? AND content_version=?`

	// 重启还未请求 embedding 时，用同模型的最近有效向量维数续建，不混用多个空间。
	sqlLatestRecallChunkDimensions = `SELECT v.dimensions FROM recall_vectors v INDEXED BY idx_recall_vectors_ready
CROSS JOIN recall_valid_documents d ON d.id=v.document_id AND d.source_version=v.content_version
WHERE v.model_key=?1 AND v.dimensions>0 AND length(v.vector)=v.dimensions*4 AND d.index_generation=2
ORDER BY v.document_id DESC LIMIT 1`

	sqlRecallExpectedChunkDimensions = `CASE WHEN ?2>0 THEN ?3 ELSE (` + sqlLatestRecallChunkDimensions + `) END`

	sqlListPendingRecallChunkVectors = `WITH expected(dimensions) AS MATERIALIZED (SELECT ` + sqlRecallExpectedChunkDimensions + `),
missing(id) AS MATERIALIZED (
 SELECT d.id FROM recall_documents d INDEXED BY idx_recall_documents_gen2
 CROSS JOIN expected e
 WHERE d.source_kind IN ('message_chunk', 'summary_chunk')
   AND NOT EXISTS (
    SELECT 1 FROM recall_vectors v INDEXED BY idx_recall_vectors_ready
    WHERE v.model_key=?1 AND v.document_id=d.id AND v.content_version=d.source_version
      AND v.dimensions=e.dimensions AND v.dimensions>0 AND length(v.vector)=v.dimensions*4
   )
 ORDER BY d.id
)
SELECT d.id, d.source_kind, d.source_id, d.segment_no, d.session_key, d.source_version, d.content, d.event_from, d.event_to
FROM missing m CROSS JOIN recall_valid_documents d ON d.id=m.id
LIMIT ?4`

	// 读写同条语句，发布时重新确认所有目标索引均已就绪，不依赖 worker 的分次快照。
	sqlActivateRecallChunks = `WITH expected(dimensions) AS MATERIALIZED (SELECT ` + sqlRecallExpectedChunkDimensions + `),
missing(id) AS MATERIALIZED (
 SELECT d.id FROM recall_documents d INDEXED BY idx_recall_documents_gen2
 CROSS JOIN expected e
 WHERE ?1<>'' AND d.source_kind IN ('message_chunk', 'summary_chunk')
   AND NOT EXISTS (
    SELECT 1 FROM recall_vectors v INDEXED BY idx_recall_vectors_ready
    WHERE v.model_key=?1 AND v.document_id=d.id AND v.content_version=d.source_version
      AND v.dimensions=e.dimensions AND v.dimensions>0 AND length(v.vector)=v.dimensions*4
   )
)
UPDATE recall_index_state SET active_generation=2
WHERE id=1 AND active_generation=1
 AND NOT EXISTS (SELECT 1 FROM recall_chunk_buckets WHERE indexed_revision<revision)
 AND NOT EXISTS (
  SELECT 1 FROM conversation_summary s INDEXED BY idx_conversation_summary_version
  WHERE NOT EXISTS (
   SELECT 1 FROM recall_indexed_sources i
   WHERE i.source_kind='summary_chunk' AND i.source_id=s.id AND i.source_version>=s.content_version
  )
 )
 AND (?1='' OR NOT EXISTS (SELECT 1 FROM missing m CROSS JOIN recall_valid_documents d ON d.id=m.id))`

	sqlPruneLegacyRecallFTS   = `DELETE FROM recall_fts`
	sqlPruneLegacyRecallSpans = `DELETE FROM recall_document_messages
WHERE document_id IN (SELECT id FROM recall_documents WHERE source_kind IN ('message', 'summary'))`
	sqlPruneLegacyRecallVectors = `DELETE FROM recall_vectors
WHERE document_id IN (SELECT id FROM recall_documents WHERE source_kind IN ('message', 'summary'))`
	sqlPruneLegacyRecallDocuments = `DELETE FROM recall_documents WHERE source_kind IN ('message', 'summary')`
	sqlPruneLegacyRecallSources   = `DELETE FROM recall_indexed_sources WHERE source_kind IN ('message', 'summary')`
	sqlPruneOrphanRecallSpans     = `DELETE FROM recall_document_messages
WHERE NOT EXISTS (
 SELECT 1 FROM recall_documents d WHERE d.id=recall_document_messages.document_id)`
	sqlPruneStaleRecallVectors = `DELETE FROM recall_vectors
WHERE NOT EXISTS (
 SELECT 1 FROM recall_documents d WHERE d.id=recall_vectors.document_id AND d.source_version=recall_vectors.content_version)`
	sqlPruneAbandonedModelVectors = `WITH expected(dimensions) AS MATERIALIZED (
 SELECT (` + sqlLatestRecallChunkDimensions + `)
),
missing(id) AS MATERIALIZED (
 SELECT d.id FROM recall_documents d INDEXED BY idx_recall_documents_gen2
 CROSS JOIN expected e
 WHERE d.source_kind IN ('message_chunk', 'summary_chunk')
   AND NOT EXISTS (
    SELECT 1 FROM recall_vectors v INDEXED BY idx_recall_vectors_ready
    WHERE v.model_key=?1 AND v.document_id=d.id AND v.content_version=d.source_version
      AND v.dimensions=e.dimensions AND v.dimensions>0 AND length(v.vector)=v.dimensions*4
   )
)
DELETE FROM recall_vectors
WHERE ?1<>'' AND model_key<>?1
  AND NOT EXISTS (SELECT 1 FROM missing m CROSS JOIN recall_valid_documents d ON d.id=m.id)`
	sqlOptimizeRecallFTS          = `INSERT INTO recall_fts(recall_fts) VALUES('optimize')`
	sqlOptimizeRecallChunkFTS     = `INSERT INTO recall_chunk_fts(recall_chunk_fts) VALUES('optimize')`
	sqlFreelistCount              = `PRAGMA freelist_count`
	sqlVacuum                     = `VACUUM`
	sqlTruncateWAL                = `PRAGMA wal_checkpoint(TRUNCATE)`

	sqlLoadRecallChunkSpans = `SELECT r.from_rune, r.to_rune, m.id, m.timestamp, m.user_id
FROM recall_valid_documents d JOIN recall_document_messages r ON r.document_id=d.id
JOIN messages m ON m.id=r.message_row_id AND m.content_version=r.source_version AND m.session_key=d.session_key
WHERE d.id=? AND d.session_key=? AND d.source_version=? AND d.source_kind='message_chunk'
ORDER BY r.position`
	sqlRecallSummaryDocumentExists = `SELECT EXISTS(SELECT 1 FROM recall_valid_documents d WHERE d.id=? AND d.session_key=? AND d.source_version=? AND d.source_kind=?)`

	sqlListDirtyRecallSources = `
SELECT 'message', m.id, m.session_key, m.content_version, m.message_id, m.group_id, m.user_id, m.parts, m.timestamp, m.message_type,
       '', '', '', NULL, NULL
FROM messages m
LEFT JOIN recall_indexed_sources i ON i.source_kind='message' AND i.source_id=m.id
WHERE m.session_key <> '' AND COALESCE(i.source_version, 0) < m.content_version
UNION ALL
SELECT 'summary', s.id, s.chat_id, s.content_version, '', '', '', '[]', s.created_at, 'summary',
       s.text, s.keywords, s.decisions, s.event_from, s.event_to
FROM conversation_summary s
LEFT JOIN recall_indexed_sources i ON i.source_kind='summary' AND i.source_id=s.id
WHERE COALESCE(i.source_version, 0) < s.content_version
ORDER BY 2, 1 LIMIT ?`

	sqlDeleteRecallFTSBySource = `DELETE FROM recall_fts WHERE rowid IN (
 SELECT id FROM recall_documents WHERE source_kind=? AND source_id=?)`
	sqlDeleteRecallDocumentMessagesBySource = `DELETE FROM recall_document_messages WHERE document_id IN (
	 SELECT id FROM recall_documents WHERE source_kind=? AND source_id=?)`
	sqlDeleteRecallVectorsBySource = `DELETE FROM recall_vectors WHERE document_id IN (
	 SELECT id FROM recall_documents WHERE source_kind=? AND source_id=?)`
	sqlDeleteRecallDocsBySource = `DELETE FROM recall_documents WHERE source_kind=? AND source_id=?`
	sqlInsertRecallDocument     = `INSERT INTO recall_documents
 (session_key, source_kind, source_id, segment_no, source_version, content, content_hash, event_from, event_to)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`
	sqlInsertRecallFTS             = `INSERT INTO recall_fts(rowid, content) VALUES (?, ?)`
	sqlInsertRecallDocumentMessage = `INSERT INTO recall_document_messages
 (document_id, message_row_id, source_version, position, from_rune, to_rune) VALUES (?, ?, ?, ?, ?, ?)`
	sqlUpsertRecallIndexedSource = `INSERT INTO recall_indexed_sources(source_kind, source_id, source_version, indexed_at)
 VALUES (?, ?, ?, strftime('%s','now'))
 ON CONFLICT(source_kind, source_id) DO UPDATE SET source_version=excluded.source_version, indexed_at=excluded.indexed_at`

	sqlListPendingRecallVectors = `SELECT d.id, d.source_kind, d.source_id, d.segment_no, d.session_key, d.source_version, d.content, d.event_from, d.event_to
FROM recall_documents d
LEFT JOIN recall_vectors v ON v.document_id=d.id AND v.model_key=? AND v.content_version=d.source_version AND (?<=0 OR v.dimensions=?)
WHERE v.document_id IS NULL ORDER BY d.id LIMIT ?`
	sqlUpsertRecallVector = `INSERT INTO recall_vectors(document_id, model_key, content_version, dimensions, vector)
SELECT ?1, ?2, ?3, ?4, ?5 FROM recall_valid_documents WHERE id=?1 AND source_version=?3
ON CONFLICT(document_id, model_key) DO UPDATE SET content_version=excluded.content_version, dimensions=excluded.dimensions, vector=excluded.vector`

	sqlRecallLexical = `SELECT d.id, d.session_key, d.source_kind, d.source_id, d.segment_no, d.source_version, d.content, d.event_from, d.event_to, bm25(recall_fts)
FROM recall_fts JOIN recall_valid_documents d ON d.id=recall_fts.rowid
WHERE recall_fts MATCH ?
 AND d.session_key IN (SELECT value FROM json_each(?))
 AND ((? IS NULL AND ? IS NULL) OR (d.event_from IS NOT NULL AND d.event_to IS NOT NULL AND (? IS NULL OR d.event_from >= ?) AND (? IS NULL OR d.event_to < ?)))
 AND d.index_generation=COALESCE(NULLIF(?,0),(SELECT active_generation FROM recall_index_state WHERE id=1))
ORDER BY bm25(recall_fts), d.id LIMIT ?`

	sqlRecallChunkLexical = `SELECT d.id, d.session_key, d.source_kind, d.source_id, d.segment_no, d.source_version, d.content, d.event_from, d.event_to, bm25(recall_chunk_fts)
FROM recall_chunk_fts JOIN recall_valid_documents d ON d.id=recall_chunk_fts.rowid
WHERE recall_chunk_fts MATCH ?
 AND d.session_key IN (SELECT value FROM json_each(?))
 AND ((? IS NULL AND ? IS NULL) OR (d.event_from IS NOT NULL AND d.event_to IS NOT NULL AND (? IS NULL OR d.event_from >= ?) AND (? IS NULL OR d.event_to < ?)))
 AND d.index_generation=?
ORDER BY bm25(recall_chunk_fts), d.id LIMIT ?`

	sqlRecallSubstring = `SELECT d.id, d.session_key, d.source_kind, d.source_id, d.segment_no, d.source_version, d.content, d.event_from, d.event_to, 0.0
FROM recall_valid_documents d
WHERE instr(d.content, ?) > 0
 AND d.session_key IN (SELECT value FROM json_each(?))
 AND ((? IS NULL AND ? IS NULL) OR (d.event_from IS NOT NULL AND d.event_to IS NOT NULL AND (? IS NULL OR d.event_from >= ?) AND (? IS NULL OR d.event_to < ?)))
 AND d.index_generation=COALESCE(NULLIF(?,0),(SELECT active_generation FROM recall_index_state WHERE id=1))
ORDER BY d.event_from DESC, d.id DESC LIMIT ?`

	sqlRecallCoverageWithVectors = `WITH p AS MATERIALIZED (
	 SELECT ?1 AS scope_json, ?2 AS model_key, ?3 AS dimensions, ?4 AS time_from, ?5 AS time_to,
	        (SELECT active_generation FROM recall_index_state WHERE id=1) AS generation
	), scoped AS MATERIALIZED (
	 SELECT d.id, d.source_version, d.event_from, d.event_to
	 FROM p CROSS JOIN recall_valid_documents d
	 WHERE d.index_generation=p.generation AND d.session_key IN (SELECT value FROM json_each(?1))
	), eligible AS MATERIALIZED (
	 SELECT d.id, d.source_version FROM scoped d
	 WHERE (?4 IS NULL AND ?5 IS NULL) OR
	       (d.event_from IS NOT NULL AND d.event_to IS NOT NULL AND (?4 IS NULL OR d.event_from>=?4) AND (?5 IS NULL OR d.event_to<?5))
	), vector_state AS MATERIALIZED (
	 SELECT EXISTS(
	  SELECT 1 FROM recall_vectors v INDEXED BY idx_recall_vectors_ready
	  WHERE v.model_key=?2 AND v.document_id=d.id AND v.content_version=d.source_version
	    AND (?3<=0 OR v.dimensions=?3) AND v.dimensions>0 AND length(v.vector)=v.dimensions*4
	 ) AS ready
	 FROM eligible d
	 WHERE ?2<>''
	)
	SELECT
	 EXISTS(SELECT 1 FROM p JOIN messages m ON p.generation=1 AND m.session_key IN (SELECT value FROM json_each(?1))
	   LEFT JOIN recall_indexed_sources i ON i.source_kind='message' AND i.source_id=m.id
	   WHERE COALESCE(i.source_version,0)<m.content_version
	   AND ((?4 IS NULL AND ?5 IS NULL) OR (m.timestamp>0 AND (?4 IS NULL OR m.timestamp>=?4) AND (?5 IS NULL OR m.timestamp<?5))))
	 OR EXISTS(SELECT 1 FROM p JOIN recall_chunk_buckets b ON p.generation=2 AND b.indexed_revision<b.revision AND b.session_key IN (SELECT value FROM json_each(?1))
	    WHERE EXISTS(SELECT 1 FROM messages m WHERE m.session_key=b.session_key AND (
	     (b.unknown_message_id<>0 AND m.id=b.unknown_message_id AND ?4 IS NULL AND ?5 IS NULL)
	     OR (b.unknown_message_id=0 AND m.timestamp>0 AND m.timestamp>=b.bucket_start AND m.timestamp<b.bucket_start+600
	      AND (?4 IS NULL OR m.timestamp>=?4) AND (?5 IS NULL OR m.timestamp<?5)))))
	 OR EXISTS(SELECT 1 FROM p JOIN conversation_summary s ON s.chat_id IN (SELECT value FROM json_each(?1))
	   LEFT JOIN recall_indexed_sources i ON i.source_kind=CASE p.generation WHEN 1 THEN 'summary' ELSE 'summary_chunk' END AND i.source_id=s.id
	   WHERE COALESCE(i.source_version,0)<s.content_version
	   AND ((?4 IS NULL AND ?5 IS NULL) OR (s.event_from IS NOT NULL AND s.event_to IS NOT NULL AND (?4 IS NULL OR s.event_from>=?4) AND (?5 IS NULL OR s.event_to<?5))))
	 OR EXISTS(SELECT 1 FROM vector_state WHERE ready=0),
	 EXISTS(SELECT 1 FROM scoped WHERE event_from IS NULL OR event_to IS NULL),
	 EXISTS(SELECT 1 FROM scoped d WHERE (d.event_from < ?4 AND d.event_to >= ?4)
	    OR (d.event_from < ?5 AND d.event_to >= ?5)),
	 EXISTS(SELECT 1 FROM vector_state WHERE ready=1),
	 (SELECT generation FROM p)`

	sqlRecallVectorWithDimensions = `WITH scoped AS MATERIALIZED (
	 SELECT d.id, d.session_key, d.source_kind, d.source_id, d.segment_no, d.source_version, d.content, d.event_from, d.event_to, v.vector
	 FROM recall_valid_documents d CROSS JOIN recall_vectors v ON v.document_id=d.id AND v.model_key=? AND v.content_version=d.source_version
	 WHERE d.session_key IN (SELECT value FROM json_each(?)) AND v.dimensions=? AND length(v.vector)=v.dimensions*4
	  AND ((? IS NULL AND ? IS NULL) OR (d.event_from IS NOT NULL AND d.event_to IS NOT NULL AND (? IS NULL OR d.event_from >= ?) AND (? IS NULL OR d.event_to < ?)))
	  AND d.index_generation=COALESCE(NULLIF(?,0),(SELECT active_generation FROM recall_index_state WHERE id=1))
	), scored AS MATERIALIZED (
	 SELECT id, session_key, source_kind, source_id, segment_no, source_version, content, event_from, event_to,
	        vec_distance_cosine(vector, ?) AS distance
	 FROM scoped
	)
SELECT id, session_key, source_kind, source_id, segment_no, source_version, content, event_from, event_to, distance
FROM scored WHERE (? IS NULL OR 1.0-distance >= ?)
ORDER BY distance, id LIMIT ?`

	sqlRecallAnchor = `SELECT timestamp, user_id, parts, message_type FROM messages WHERE id=? AND session_key=? AND content_version=?`
	sqlRecallBefore = `SELECT id, timestamp, user_id, parts FROM messages
WHERE session_key=? AND (timestamp < ? OR (timestamp=? AND id < ?))
 AND (? IS NULL OR timestamp >= ?) AND (? IS NULL OR timestamp < ?)
ORDER BY timestamp DESC, id DESC LIMIT ?`
	sqlRecallAfter = `SELECT id, timestamp, user_id, parts FROM messages
WHERE session_key=? AND (timestamp > ? OR (timestamp=? AND id > ?))
 AND (? IS NULL OR timestamp >= ?) AND (? IS NULL OR timestamp < ?)
ORDER BY timestamp, id LIMIT ?`

	sqlRecallMessageVersion = `SELECT content_version FROM messages WHERE id=? AND session_key=?`
	sqlRecallSummaryVersion = `SELECT content_version FROM conversation_summary WHERE id=? AND chat_id=?`

	sqlExistsPluginSchedule          = `SELECT EXISTS(SELECT 1 FROM plugin_schedules WHERE plugin = ? AND id = ?)`
	sqlCountPluginSchedules          = `SELECT COUNT(*) FROM plugin_schedules WHERE plugin = ?`
	sqlCountPluginGroupSchedules     = `SELECT COUNT(*) FROM plugin_schedules WHERE plugin = ? AND group_id = ?`
	sqlUpsertPluginSchedule          = `INSERT INTO plugin_schedules (plugin, id, fire_at, group_id, user_id, created_at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(plugin, id) DO UPDATE SET fire_at=excluded.fire_at, group_id=excluded.group_id, user_id=excluded.user_id, created_at=excluded.created_at`
	sqlDeletePluginSchedule          = `DELETE FROM plugin_schedules WHERE plugin = ? AND id = ?`
	sqlClaimDuePluginSchedule        = `DELETE FROM plugin_schedules WHERE plugin = ? AND id = ? AND fire_at = ?`
	sqlListPluginSchedules           = `SELECT plugin, id, fire_at, group_id, user_id, created_at FROM plugin_schedules ORDER BY fire_at, plugin, id`
	sqlListDuePluginSchedules        = `SELECT plugin, id, fire_at, group_id, user_id, created_at FROM plugin_schedules WHERE fire_at <= ? ORDER BY fire_at, plugin, id`
	sqlNextPluginScheduleFireAt      = `SELECT fire_at FROM plugin_schedules ORDER BY fire_at ASC LIMIT 1`
	sqlDeletePluginSchedulesByPlugin = `DELETE FROM plugin_schedules WHERE plugin = ?`
	sqlDeleteAllPluginSchedules      = `DELETE FROM plugin_schedules`

	sqlGetAgentPlatform = `SELECT agent, platform, active_platform,
	 COALESCE(NULLIF(trim(platform_config), ''), platform) AS platform_config,
	 CASE WHEN trim(active_platform_config) <> '' THEN active_platform_config ELSE active_platform END AS active_platform_config,
	 updated_at
	 FROM agent_platform WHERE agent = ?`

	sqlUpsertAgentPlatform = `INSERT INTO agent_platform (agent, platform, active_platform, platform_config, active_platform_config, updated_at) VALUES (?, ?, ?, ?, ?, ?)
	 ON CONFLICT(agent) DO UPDATE SET
	 platform=excluded.platform,
	 platform_config=excluded.platform_config,
	 active_platform=CASE WHEN excluded.active_platform <> '' THEN excluded.active_platform ELSE agent_platform.active_platform END,
	 active_platform_config=CASE WHEN excluded.active_platform_config <> '' THEN excluded.active_platform_config ELSE agent_platform.active_platform_config END,
	 updated_at=excluded.updated_at`

	sqlSetActiveAgentPlatform = `UPDATE agent_platform SET platform = ?, active_platform = ?, platform_config = ?, active_platform_config = ?, updated_at = ? WHERE agent = ?`

	sqlListAgentPlatforms = `SELECT agent, platform, active_platform,
	 COALESCE(NULLIF(trim(platform_config), ''), platform) AS platform_config,
	 CASE WHEN trim(active_platform_config) <> '' THEN active_platform_config ELSE active_platform END AS active_platform_config,
	 updated_at
	 FROM agent_platform ORDER BY agent`

	sqlExistsPlatformConfig = `SELECT EXISTS(SELECT 1 FROM platform_configs WHERE name = ?)`

	sqlGetPlatformConfig = `SELECT name, display_name, platform, config_json, created_at, updated_at FROM platform_configs WHERE name = ?`

	sqlGetPlatformConfigMeta = `SELECT platform, name, display_name FROM platform_configs WHERE name = ?`

	sqlInsertPlatformConfig = `INSERT INTO platform_configs (name, display_name, platform, config_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`

	sqlUpsertPlatformConfig = `INSERT INTO platform_configs (name, display_name, platform, config_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)
	 ON CONFLICT(name) DO UPDATE SET
	 display_name=CASE WHEN excluded.display_name <> '' THEN excluded.display_name ELSE platform_configs.display_name END,
	 platform=excluded.platform,
	 config_json=excluded.config_json,
	 updated_at=excluded.updated_at`

	sqlSeedPlatformConfig = `INSERT OR IGNORE INTO platform_configs (name, display_name, platform, config_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`

	sqlDeletePlatformConfig = `DELETE FROM platform_configs WHERE name = ?`

	sqlListPlatformConfigs = `SELECT name, display_name, platform, config_json, created_at, updated_at FROM platform_configs ORDER BY platform ASC, name ASC`

	sqlListAgentsReferencingPlatformConfig = `SELECT agent FROM agent_platform
	 WHERE COALESCE(NULLIF(trim(platform_config), ''), platform) = ?
	 ORDER BY agent ASC`

	sqlGetAnyActivePlatform = `SELECT active_platform,
	 CASE WHEN trim(active_platform_config) <> '' THEN active_platform_config ELSE active_platform END AS active_platform_config
	 FROM agent_platform WHERE active_platform <> '' OR active_platform_config <> '' ORDER BY updated_at DESC, agent ASC LIMIT 1`

	sqlClearOtherActivePlatforms = `UPDATE agent_platform SET active_platform = '', active_platform_config = '' WHERE agent <> ? AND (active_platform <> '' OR active_platform_config <> '')`

	sqlDeleteAgentPlatformByAgent = `DELETE FROM agent_platform WHERE agent = ?`

	sqlSeedAgentPlatformIfNotExists = `INSERT OR IGNORE INTO agent_platform (agent, platform, active_platform, platform_config, active_platform_config, updated_at) VALUES (?, ?, '', ?, '', ?)`

	sqlDeletePersonaByAgent = `DELETE FROM persona WHERE agent = ?`

	sqlSeedPersonaIfNotExists = `INSERT OR IGNORE INTO persona (agent, name, system_prompt) VALUES (?, ?, ?)`

	sqlCountLLMModels = `SELECT COUNT(*) FROM llm_models`

	sqlExistsLLMModel = `SELECT EXISTS(SELECT 1 FROM llm_models WHERE name = ?)`

	sqlGetLLMModel = `SELECT name, provider, base_url, api_key, model, temperature, max_tokens, updated_at FROM llm_models WHERE name = ?`

	sqlListLLMModels = `SELECT name, provider, base_url, api_key, model, temperature, max_tokens, updated_at FROM llm_models ORDER BY name ASC`

	sqlInsertLLMModel = `INSERT INTO llm_models (name, provider, base_url, api_key, model, temperature, max_tokens, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`

	sqlUpsertLLMModel = `INSERT INTO llm_models (name, provider, base_url, api_key, model, temperature, max_tokens, updated_at)
	 VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	 ON CONFLICT(name) DO UPDATE SET
	 provider=excluded.provider,
	 base_url=excluded.base_url,
	 api_key=excluded.api_key,
	 model=excluded.model,
	 temperature=excluded.temperature,
	 max_tokens=excluded.max_tokens,
	 updated_at=excluded.updated_at`

	sqlDeleteLLMModel = `DELETE FROM llm_models WHERE name = ?`

	sqlListAgentsReferencingModel = `SELECT name, chat_model, vision_model FROM agents WHERE chat_model = ? OR vision_model = ? ORDER BY name ASC`

	sqlCountLLMSettings = `SELECT COUNT(*) FROM llm_settings WHERE id = 1`

	sqlGetLLMSettings = `SELECT timeout_seconds, embedding_model, recall_min_similarity, updated_at FROM llm_settings WHERE id = 1`

	sqlUpsertLLMSettings = `INSERT INTO llm_settings (id, timeout_seconds, embedding_model, recall_min_similarity, updated_at)
	 VALUES (1, ?, ?, ?, ?)
	 ON CONFLICT(id) DO UPDATE SET
	 timeout_seconds=excluded.timeout_seconds,
	 embedding_model=excluded.embedding_model,
	 recall_min_similarity=excluded.recall_min_similarity,
	 updated_at=excluded.updated_at`

	sqlCountAgents = `SELECT COUNT(*) FROM agents`

	sqlExistsAgent = `SELECT EXISTS(SELECT 1 FROM agents WHERE name = ?)`

	sqlGetAgentIsActive = `SELECT is_active FROM agents WHERE name = ?`

	sqlListAgentsWithEmptyChatModel = `SELECT name FROM agents WHERE trim(chat_model) = '' ORDER BY name ASC`

	sqlGetActiveAgentName = `SELECT name FROM agents WHERE is_active = 1 LIMIT 1`

	sqlSelectAgentProfileBase = `SELECT
	 a.name, a.description, a.is_active,
	 a.chat_model, a.vision_model, a.temperature, a.max_tokens, a.tools_enabled,
	 a.facts_per_member, a.jargon_cap, a.describe_recent_rounds, a.describe_per_turn_cap,
	 a.created_at, a.updated_at,
	 COALESCE(NULLIF(trim(p.name), ''), a.name) AS display_name,
	 COALESCE(p.system_prompt, '') AS system_prompt,
	 COALESCE(NULLIF(trim(pc.platform), ''), NULLIF(trim(ap.platform), ''), 'onebot') AS platform,
	 COALESCE(ap.active_platform, '') AS active_platform,
	 COALESCE(NULLIF(trim(ap.platform_config), ''), NULLIF(trim(ap.platform), ''), 'onebot') AS platform_config,
	 COALESCE(NULLIF(trim(pc.display_name), ''), NULLIF(trim(ap.platform_config), ''), NULLIF(trim(ap.platform), ''), 'onebot') AS platform_config_display_name,
	 CASE WHEN trim(COALESCE(ap.active_platform_config, '')) <> '' THEN ap.active_platform_config ELSE COALESCE(ap.active_platform, '') END AS active_platform_config
	 FROM agents a
	 LEFT JOIN persona p ON p.agent = a.name
	 LEFT JOIN agent_platform ap ON ap.agent = a.name
	 LEFT JOIN platform_configs pc ON pc.name = COALESCE(NULLIF(trim(ap.platform_config), ''), ap.platform)`

	sqlGetAgentProfile = sqlSelectAgentProfileBase + ` WHERE a.name = ?`

	sqlGetActiveAgentProfile = sqlSelectAgentProfileBase + ` WHERE a.is_active = 1 LIMIT 1`

	sqlListAgentProfiles = sqlSelectAgentProfileBase + ` ORDER BY a.is_active DESC, a.created_at ASC, a.name ASC`

	sqlInsertAgent = `INSERT INTO agents (
	 name, description, is_active, chat_model, vision_model, temperature, max_tokens, tools_enabled,
	 facts_per_member, jargon_cap, describe_recent_rounds, describe_per_turn_cap, created_at, updated_at
	 ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

	sqlUpdateAgent = `UPDATE agents SET
	 description=?, chat_model=?, vision_model=?, temperature=?, max_tokens=?, tools_enabled=?,
	 facts_per_member=?, jargon_cap=?, describe_recent_rounds=?, describe_per_turn_cap=?, updated_at=?
	 WHERE name=?`

	sqlDeactivateAllAgents = `UPDATE agents SET is_active = 0 WHERE is_active = 1`

	sqlActivateAgentByName = `UPDATE agents SET is_active = 1, updated_at = ? WHERE name = ?`

	sqlDeleteAgent = `DELETE FROM agents WHERE name = ?`

	sqlUpsertChatGroupMeta = `INSERT INTO chat_groups (group_id, name, last_active_at, updated_at)
	 VALUES (?1, ?2, ?3, ?4)
	 ON CONFLICT(group_id) DO UPDATE SET
	 name = CASE WHEN excluded.name <> '' THEN excluded.name ELSE chat_groups.name END,
	 last_active_at = CASE WHEN excluded.last_active_at > chat_groups.last_active_at THEN excluded.last_active_at ELSE chat_groups.last_active_at END,
	 updated_at = excluded.updated_at`

	sqlUpdateChatGroupRemark = `INSERT INTO chat_groups (group_id, remark, updated_at)
	 VALUES (?1, ?2, ?3)
	 ON CONFLICT(group_id) DO UPDATE SET
	 remark = excluded.remark,
	 updated_at = excluded.updated_at`

	sqlSyncChatGroupName = `INSERT INTO chat_groups (group_id, name, remark, updated_at)
	 VALUES (?1, ?2, '', ?3)
	 ON CONFLICT(group_id) DO UPDATE SET
	 name = excluded.name,
	 remark = '',
	 updated_at = excluded.updated_at`

	sqlGetChatGroupMeta = `SELECT group_id, name, remark, last_active_at, updated_at FROM chat_groups WHERE group_id = ?1`

	sqlListChatGroupMetas = `SELECT group_id, name, remark, last_active_at, updated_at FROM chat_groups`

	sqlUpsertChatMemberMeta = `INSERT INTO chat_members (group_id, user_id, display_name, last_active_at, updated_at)
	 VALUES (?1, ?2, ?3, ?4, ?5)
	 ON CONFLICT(group_id, user_id) DO UPDATE SET
	 display_name = CASE WHEN excluded.display_name <> '' THEN excluded.display_name ELSE chat_members.display_name END,
	 last_active_at = CASE WHEN excluded.last_active_at > chat_members.last_active_at THEN excluded.last_active_at ELSE chat_members.last_active_at END,
	 updated_at = excluded.updated_at`

	sqlUpdateChatMemberRemark = `INSERT INTO chat_members (group_id, user_id, remark, updated_at)
	 VALUES (?1, ?2, ?3, ?4)
	 ON CONFLICT(group_id, user_id) DO UPDATE SET
	 remark = excluded.remark,
	 updated_at = excluded.updated_at`

	sqlSyncChatMemberName = `INSERT INTO chat_members (group_id, user_id, display_name, remark, updated_at)
	 VALUES (?1, ?2, ?3, '', ?4)
	 ON CONFLICT(group_id, user_id) DO UPDATE SET
	 display_name = excluded.display_name,
	 remark = '',
	 updated_at = excluded.updated_at`

	sqlGetChatMemberMeta = `SELECT group_id, user_id, display_name, remark, last_active_at, updated_at FROM chat_members WHERE group_id = ?1 AND user_id = ?2`

	sqlListChatMemberMetas = `SELECT group_id, user_id, display_name, remark, last_active_at, updated_at FROM chat_members WHERE group_id = ?1`

	sqlListGroupSummaries = `WITH all_groups(group_id) AS (
	 SELECT group_id FROM chat_groups WHERE trim(group_id) <> ''
	 UNION
	 SELECT group_id FROM group_config WHERE trim(group_id) <> ''
	 UNION
	 SELECT group_id FROM group_profile WHERE trim(group_id) <> ''
	 UNION
	 SELECT DISTINCT group_id FROM group_jargon WHERE trim(group_id) <> ''
	 UNION
	 SELECT DISTINCT group_id FROM member_facts WHERE trim(group_id) <> ''
	 UNION
	 SELECT group_id FROM bot_state WHERE trim(group_id) <> '' AND group_id NOT LIKE 'private:%'
	),
	jargon_agg AS (
	 SELECT group_id,
	        COUNT(*) AS total,
	        SUM(CASE WHEN status = 'pending' THEN 1 ELSE 0 END) AS pending
	 FROM group_jargon
	 GROUP BY group_id
	),
	fact_agg AS (
	 SELECT group_id,
	        COUNT(DISTINCT user_id) AS member_count,
	        COUNT(*) AS fact_count
	 FROM member_facts
	 WHERE group_id <> ''
	 GROUP BY group_id
	)
	SELECT g.group_id,
	       COALESCE(cg.name, ''),
	       COALESCE(cg.remark, ''),
	       CASE WHEN gc.group_id IS NOT NULL THEN 1 ELSE 0 END AS configured,
	       COALESCE(gc.mode, ''),
	       COALESCE(gc.energy_max, 0),
	       COALESCE(gc.group_mgmt_enabled, 1),
	       CASE WHEN gp.group_id IS NOT NULL THEN 1 ELSE 0 END AS has_profile,
	       COALESCE(gp.culture, ''),
	       COALESCE(gp.topics, '[]'),
	       COALESCE(ja.total, 0),
	       COALESCE(ja.pending, 0),
	       COALESCE(fa.member_count, 0),
	       COALESCE(fa.fact_count, 0),
	       CASE WHEN bs.group_id IS NOT NULL THEN 1 ELSE 0 END AS has_bot_state,
	       COALESCE(cg.last_active_at, 0) AS last_active_at
	FROM all_groups g
	LEFT JOIN chat_groups cg ON cg.group_id = g.group_id
	LEFT JOIN group_config gc ON gc.group_id = g.group_id
	LEFT JOIN group_profile gp ON gp.group_id = g.group_id
	LEFT JOIN jargon_agg ja ON ja.group_id = g.group_id
	LEFT JOIN fact_agg fa ON fa.group_id = g.group_id
	LEFT JOIN bot_state bs ON bs.group_id = g.group_id
	ORDER BY last_active_at DESC, g.group_id ASC`

	sqlPrivateFactSummary = `SELECT COUNT(DISTINCT user_id), COUNT(*) FROM member_facts WHERE group_id = ''`

	sqlListPrivateStateSessions = `SELECT bs.group_id,
	 substr(bs.group_id, 9) AS user_id,
	 COALESCE(cm.display_name, ''),
	 COALESCE(cm.remark, ''),
	 COALESCE(cm.last_active_at, 0) AS last_active_at
	FROM bot_state bs
	LEFT JOIN chat_members cm ON cm.group_id = '' AND cm.user_id = substr(bs.group_id, 9)
	WHERE bs.group_id LIKE 'private:%' AND length(trim(substr(bs.group_id, 9))) > 0
	ORDER BY last_active_at DESC, bs.group_id ASC`

	sqlListPrivateSessions = `WITH all_private(user_id) AS (
	 SELECT trim(user_id) FROM chat_members WHERE group_id = '' AND trim(user_id) <> ''
	 UNION
	 SELECT trim(substr(group_id, 9)) FROM bot_state WHERE group_id LIKE 'private:%' AND length(trim(substr(group_id, 9))) > 0
	 UNION
	 SELECT DISTINCT trim(user_id) FROM member_facts WHERE group_id = '' AND trim(user_id) <> ''
	 UNION
	 SELECT DISTINCT trim(substr(chat_id, 9)) FROM conversation_summary WHERE chat_id LIKE 'private:%' AND length(trim(substr(chat_id, 9))) > 0
	)
	SELECT 'private:' || p.user_id AS session_key,
	       p.user_id,
	       COALESCE(cm.display_name, ''),
	       COALESCE(cm.remark, ''),
	       CASE WHEN bs.group_id IS NOT NULL THEN 1 ELSE 0 END AS has_bot_state,
	       COALESCE(cm.last_active_at, 0) AS last_active_at
	FROM all_private p
	LEFT JOIN chat_members cm ON cm.group_id = '' AND cm.user_id = p.user_id
	LEFT JOIN bot_state bs ON bs.group_id = 'private:' || p.user_id
	ORDER BY last_active_at DESC, p.user_id ASC`

	sqlListFactMembers = `WITH fact_agg AS (
	 SELECT user_id,
	        COUNT(*) AS fact_count,
	        MIN(id) AS first_id
	 FROM member_facts
	 WHERE group_id = ?1
	 GROUP BY user_id
	)
	SELECT fa.user_id,
	       COALESCE(cm.display_name, ''),
	       COALESCE(cm.remark, ''),
	       fa.fact_count,
	       COALESCE(mf.fact, ''),
	       COALESCE(cm.last_active_at, 0) AS last_active_at
	FROM fact_agg fa
	LEFT JOIN member_facts mf ON mf.id = fa.first_id
	LEFT JOIN chat_members cm ON cm.group_id = ?1 AND cm.user_id = fa.user_id
	ORDER BY last_active_at DESC, fa.fact_count DESC, fa.user_id ASC`
)
