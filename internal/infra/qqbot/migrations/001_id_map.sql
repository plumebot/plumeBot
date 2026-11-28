-- Migration: 001_id_map
-- 描述: QQ 官方机器人 openid ↔ 800xxxxxxxx 11 位纯数字双向持久化映射表（私有库 qqbot_idmap.db）。
CREATE TABLE IF NOT EXISTS qqbot_id_map (
    short_id   INTEGER PRIMARY KEY AUTOINCREMENT,
    kind       TEXT    NOT NULL CHECK (kind IN ('group', 'user', 'bot')),
    openid     TEXT    NOT NULL CHECK (length(trim(openid)) > 0),
    created_at INTEGER NOT NULL DEFAULT 0,
    UNIQUE(kind, openid)
);

CREATE INDEX IF NOT EXISTS idx_qqbot_id_map_short ON qqbot_id_map(short_id);
CREATE INDEX IF NOT EXISTS idx_qqbot_id_map_openid ON qqbot_id_map(openid);

-- 首次建表时初始化自增起点，使首条分配的 short_id 恒为 80000000001。
-- WHERE NOT EXISTS 保证已有数据时幂等跳过，不会回退序列号。
INSERT INTO sqlite_sequence (name, seq)
SELECT 'qqbot_id_map', 80000000000
WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'qqbot_id_map');
