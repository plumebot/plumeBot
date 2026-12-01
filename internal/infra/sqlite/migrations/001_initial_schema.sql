-- messages：聊天消息持久化
CREATE TABLE IF NOT EXISTS messages (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    message_id  TEXT    NOT NULL,
    group_id    TEXT    NOT NULL DEFAULT '',     -- 私聊为空
    user_id     TEXT    NOT NULL,
    parts       TEXT    NOT NULL DEFAULT '[]',   -- JSON 内容段
    timestamp   INTEGER NOT NULL DEFAULT 0,     -- Unix 秒
    message_type TEXT   NOT NULL DEFAULT 'group' -- group / private
);

CREATE INDEX IF NOT EXISTS idx_messages_group_time
    ON messages(group_id, timestamp);

CREATE UNIQUE INDEX IF NOT EXISTS idx_messages_message_id
    ON messages(message_id);

-- group_profile：群聊画像
CREATE TABLE IF NOT EXISTS group_profile (
    group_id     TEXT PRIMARY KEY,
    culture      TEXT NOT NULL DEFAULT '',
    topics       TEXT NOT NULL DEFAULT '[]',     -- JSON array
    active_hours TEXT NOT NULL DEFAULT '',
    rules        TEXT NOT NULL DEFAULT '[]',     -- JSON array
    atmosphere   TEXT NOT NULL DEFAULT '[]'      -- JSON array
);

-- group_jargon：群黑话词典
CREATE TABLE IF NOT EXISTS group_jargon (
    id       INTEGER PRIMARY KEY AUTOINCREMENT,
    group_id TEXT    NOT NULL,
    jargon   TEXT    NOT NULL,
    status   TEXT    NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'confirmed')),
    UNIQUE(group_id, jargon)
);

-- member_facts：成员事实记忆
CREATE TABLE IF NOT EXISTS member_facts (
    id       INTEGER PRIMARY KEY AUTOINCREMENT,
    group_id TEXT    NOT NULL,                   -- 私聊为空
    user_id  TEXT    NOT NULL,
    fact     TEXT    NOT NULL,
    UNIQUE(group_id, user_id, fact)
);

-- persona：人格模板
CREATE TABLE IF NOT EXISTS persona (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    agent         TEXT NOT NULL DEFAULT '',
    name          TEXT NOT NULL DEFAULT '',
    system_prompt TEXT NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_persona_agent ON persona(agent);

-- bot_state：Bot 群内运行时状态
CREATE TABLE IF NOT EXISTS bot_state (
    group_id TEXT PRIMARY KEY,
    state    TEXT NOT NULL DEFAULT '{}'          -- JSON
);

-- conversation_summary：会话摘要归档
CREATE TABLE IF NOT EXISTS conversation_summary (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    chat_id    TEXT    NOT NULL,                -- 群ID 或 private:UserID
    seq        INTEGER NOT NULL,
    text       TEXT    NOT NULL DEFAULT '',
    keywords   TEXT    NOT NULL DEFAULT '[]',   -- JSON array
    decisions  TEXT    NOT NULL DEFAULT '[]',   -- JSON array
    created_at INTEGER NOT NULL DEFAULT 0,      -- Unix 秒
    UNIQUE(chat_id, seq)
);

CREATE INDEX IF NOT EXISTS idx_conversation_summary_chat
    ON conversation_summary(chat_id, seq);

-- group_config：群静态配置覆盖（0 或空串表示走全局默认）
CREATE TABLE IF NOT EXISTS group_config (
    group_id            TEXT PRIMARY KEY,
    mode                TEXT NOT NULL DEFAULT '',    -- mention | auto
    energy_max          INTEGER NOT NULL DEFAULT 0,
    energy_cost         INTEGER NOT NULL DEFAULT 0,
    energy_recover      INTEGER NOT NULL DEFAULT 0,
    energy_threshold    INTEGER NOT NULL DEFAULT 0,
    cooldown_seconds    INTEGER NOT NULL DEFAULT 0,
    consecutive_limit   INTEGER NOT NULL DEFAULT 0,
    rest_seconds        INTEGER NOT NULL DEFAULT 0,
    quiet_hours_start   TEXT NOT NULL DEFAULT '',    -- HH:MM
    quiet_hours_end     TEXT NOT NULL DEFAULT '',    -- HH:MM
    short_message_chars INTEGER NOT NULL DEFAULT 0
);
