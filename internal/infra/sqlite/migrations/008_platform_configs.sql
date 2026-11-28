-- Migration: 008_platform_configs
-- 描述: IM 平台连接配置表（onebot / qqbot 等连接器参数全网页化管理）。
--       首启由 config.yaml 无感 Seed（环境变量覆盖值绝不落库）；运行期叠加环境变量生效。
CREATE TABLE IF NOT EXISTS platform_configs (
    platform    TEXT    PRIMARY KEY CHECK (length(trim(platform)) > 0),
    config_json TEXT    NOT NULL DEFAULT '{}',
    updated_at  INTEGER NOT NULL DEFAULT 0
);
