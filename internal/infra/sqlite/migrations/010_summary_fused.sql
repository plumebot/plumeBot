-- conversation_summary：新增二级融合标记列
ALTER TABLE conversation_summary ADD COLUMN is_fused INTEGER NOT NULL DEFAULT 0;
