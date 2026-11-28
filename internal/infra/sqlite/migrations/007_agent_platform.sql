-- Migration: 007_agent_platform
-- 描述: Agent 与 IM 平台的 1:1 绑定关系表。当前单 Agent 按 cfg.Agent.Name 查询；
--       active_platform 记录最近一次成功启动生效的平台，用于兜底消除运行期切平台至重启间的定时计划竞态窗口；
--       未来支持多 Agent 时可直接按行遍历拉起各自绑定的平台连接器。
CREATE TABLE IF NOT EXISTS agent_platform (
    agent           TEXT    PRIMARY KEY CHECK (length(trim(agent)) > 0),                                    -- 绑定的 agent 名（如 "PlumeBot"）
    platform        TEXT    NOT NULL DEFAULT 'onebot' CHECK (length(trim(platform)) > 0),                   -- 目标绑定平台标识：'onebot' | 'qqbot'
    active_platform TEXT    NOT NULL DEFAULT '' CHECK (active_platform = '' OR length(trim(active_platform)) > 0), -- 最近一次成功启动生效的平台标识
    updated_at      INTEGER NOT NULL DEFAULT 0                                                              -- 最近更新时间戳（Unix 秒）
);
