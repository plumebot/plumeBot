-- 群聊与成员元信息目录表（与 group_config 生命周期解耦，不扫描 messages 大表）

CREATE TABLE IF NOT EXISTS chat_groups (
    group_id       TEXT    PRIMARY KEY CHECK (length(trim(group_id)) > 0),
    name           TEXT    NOT NULL DEFAULT '', -- 平台同步的群名
    remark         TEXT    NOT NULL DEFAULT '', -- 管理员自定义备注名
    last_active_at INTEGER NOT NULL DEFAULT 0,  -- Unix 秒
    updated_at     INTEGER NOT NULL DEFAULT 0   -- Unix 秒
);

CREATE TABLE IF NOT EXISTS chat_members (
    group_id       TEXT    NOT NULL DEFAULT '', -- 空串表示私聊
    user_id        TEXT    NOT NULL CHECK (length(trim(user_id)) > 0),
    display_name   TEXT    NOT NULL DEFAULT '', -- 最近消息携带的群名片/昵称
    remark         TEXT    NOT NULL DEFAULT '', -- 管理员自定义备注名
    last_active_at INTEGER NOT NULL DEFAULT 0,  -- Unix 秒
    updated_at     INTEGER NOT NULL DEFAULT 0,  -- Unix 秒
    PRIMARY KEY (group_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_chat_members_group_active
    ON chat_members(group_id, last_active_at DESC, user_id);

-- 回填存量群聊 ID
INSERT OR IGNORE INTO chat_groups (group_id)
SELECT DISTINCT trim(group_id) FROM group_config WHERE trim(group_id) <> '';

INSERT OR IGNORE INTO chat_groups (group_id)
SELECT DISTINCT trim(group_id) FROM group_profile WHERE trim(group_id) <> '';

INSERT OR IGNORE INTO chat_groups (group_id)
SELECT DISTINCT trim(group_id) FROM group_jargon WHERE trim(group_id) <> '';

INSERT OR IGNORE INTO chat_groups (group_id)
SELECT DISTINCT trim(group_id) FROM member_facts WHERE trim(group_id) <> '';

INSERT OR IGNORE INTO chat_groups (group_id)
SELECT DISTINCT trim(group_id) FROM bot_state
WHERE trim(group_id) <> '' AND group_id NOT LIKE 'private:%';

-- 回填存量成员与私聊运行态用户
INSERT OR IGNORE INTO chat_members (group_id, user_id)
SELECT DISTINCT trim(group_id), trim(user_id) FROM member_facts WHERE trim(user_id) <> '';

INSERT OR IGNORE INTO chat_members (group_id, user_id)
SELECT '', trim(substr(group_id, 9)) FROM bot_state
WHERE group_id LIKE 'private:%' AND length(trim(substr(group_id, 9))) > 0;
