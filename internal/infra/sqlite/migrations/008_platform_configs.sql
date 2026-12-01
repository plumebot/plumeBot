-- platform_configs：IM 平台连接配置
CREATE TABLE IF NOT EXISTS platform_configs (
    platform    TEXT    PRIMARY KEY CHECK (length(trim(platform)) > 0),
    config_json TEXT    NOT NULL DEFAULT '{}',
    updated_at  INTEGER NOT NULL DEFAULT 0
);
