-- agent_platform：Agent 与 IM 平台绑定关系
CREATE TABLE IF NOT EXISTS agent_platform (
    agent           TEXT    PRIMARY KEY CHECK (length(trim(agent)) > 0),
    platform        TEXT    NOT NULL DEFAULT 'onebot' CHECK (length(trim(platform)) > 0),                   -- onebot | qqbot
    active_platform TEXT    NOT NULL DEFAULT '' CHECK (active_platform = '' OR length(trim(active_platform)) > 0), -- 当前生效平台
    updated_at      INTEGER NOT NULL DEFAULT 0                                                              -- Unix 秒
);
