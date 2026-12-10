-- platform_configs 升级为具名多配置池；agent_platform 增加具体配置名绑定列。
CREATE TABLE IF NOT EXISTS platform_configs_v2 (
    name         TEXT    PRIMARY KEY CHECK (length(trim(name)) > 0),
    display_name TEXT    NOT NULL DEFAULT '',
    platform     TEXT    NOT NULL CHECK (length(trim(platform)) > 0),
    config_json  TEXT    NOT NULL DEFAULT '{}',
    created_at   INTEGER NOT NULL DEFAULT 0,
    updated_at   INTEGER NOT NULL DEFAULT 0
);

INSERT INTO platform_configs_v2 (name, display_name, platform, config_json, created_at, updated_at)
SELECT
    platform,
    CASE platform
        WHEN 'onebot' THEN '默认 OneBot (NapCat)'
        WHEN 'qqbot'  THEN '默认 QQ 官方机器人'
        ELSE platform
    END,
    platform,
    config_json,
    updated_at,
    updated_at
FROM platform_configs;

DROP TABLE platform_configs;
ALTER TABLE platform_configs_v2 RENAME TO platform_configs;
CREATE INDEX IF NOT EXISTS idx_platform_configs_platform ON platform_configs(platform);

ALTER TABLE agent_platform ADD COLUMN platform_config TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_platform ADD COLUMN active_platform_config TEXT NOT NULL DEFAULT '';

UPDATE agent_platform SET platform_config = platform WHERE trim(platform_config) = '';
UPDATE agent_platform SET active_platform_config = active_platform WHERE trim(active_platform_config) = '' AND trim(active_platform) <> '';
