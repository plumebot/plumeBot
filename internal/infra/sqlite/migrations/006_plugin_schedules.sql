-- Migration: 006_plugin_schedules
-- 描述:     插件协议 v2 一次性定时计划表（架构 §8.6）。
--           计划归属 (plugin, id) 命名空间；目标会话由宿主在创建时强制绑定。
CREATE TABLE IF NOT EXISTS plugin_schedules (
    plugin     TEXT    NOT NULL,
    id         TEXT    NOT NULL,
    fire_at    INTEGER NOT NULL,
    group_id   TEXT    NOT NULL DEFAULT '',
    user_id    TEXT    NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (plugin, id)
);

CREATE INDEX IF NOT EXISTS idx_plugin_schedules_fire_at ON plugin_schedules(fire_at);
CREATE INDEX IF NOT EXISTS idx_plugin_schedules_plugin_group ON plugin_schedules(plugin, group_id);
