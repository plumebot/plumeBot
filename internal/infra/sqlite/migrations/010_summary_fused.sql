-- Migration: 010_summary_fused
-- 为 conversation_summary 增加二级融合标记列，使闲置淘汰/停机刷盘后回灌热链时
-- 能识别二级融合屏障，避免已被融合覆盖的前序一级原件重复回灌进热链。

ALTER TABLE conversation_summary ADD COLUMN is_fused INTEGER NOT NULL DEFAULT 0;
