-- QQBot openid 与 800 号段 11 位短号双向映射表。
CREATE TABLE IF NOT EXISTS qqbot_id_map (
    short_id   INTEGER PRIMARY KEY AUTOINCREMENT,
    kind       TEXT    NOT NULL CHECK (kind IN ('group', 'user', 'bot')),
    openid     TEXT    NOT NULL CHECK (length(trim(openid)) > 0),
    created_at INTEGER NOT NULL DEFAULT 0,
    UNIQUE(kind, openid)
);

CREATE INDEX IF NOT EXISTS idx_qqbot_id_map_openid ON qqbot_id_map(openid);

-- 初始化自增起点，使首条短号从 80000000001 开始。
INSERT INTO sqlite_sequence (name, seq)
SELECT 'qqbot_id_map', 80000000000
WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'qqbot_id_map');
