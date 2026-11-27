package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// Plugin 执行命名插件命令。插件为独立子进程（stdio 通信），
// 只声明意图（entity.PluginResult，协议类型为 plumebot-sdk 的类型别名），
// 宿主是唯一执行者（架构 §8.6）。
type Plugin interface {
	Execute(ctx context.Context, req entity.PluginRequest) (entity.PluginResult, error)
}

// PluginScheduleStore 是插件定时计划调度器消费的窄持久化接口（协议 v2，架构 §8.6）。
type PluginScheduleStore interface {
	// UpsertPluginSchedule 创建或覆盖 (plugin, id) 计划；新增时在单事务内校验每插件上限与每群上限，
	// 超限时返回 entity.ErrScheduleLimit（覆盖已有同 ID 计划不占用新增配额）。
	UpsertPluginSchedule(ctx context.Context, sch entity.PluginSchedule, maxPerPlugin, maxPerGroup int) error
	// DeletePluginSchedule 按 (plugin, id) 删除计划（cancel 幂等：不存在也不报错）。
	DeletePluginSchedule(ctx context.Context, plugin, id string) error
	// ClaimDuePluginSchedule 按 (plugin, id, fireAt) 原子认领并删除到期计划；
	// 若已被取消或被新 fire_at 覆盖则返回 false。
	ClaimDuePluginSchedule(ctx context.Context, plugin, id string, fireAt int64) (bool, error)
	// ListPluginSchedules 列出全部待执行计划（按 fire_at, plugin, id 升序）。
	ListPluginSchedules(ctx context.Context) ([]entity.PluginSchedule, error)
	// ListDuePluginSchedules 列出 fire_at <= nowUnix 的到期计划（按 fire_at, plugin, id 升序）。
	ListDuePluginSchedules(ctx context.Context, nowUnix int64) ([]entity.PluginSchedule, error)
	// DeletePluginSchedulesByPlugin 按插件名清理该插件全部待执行计划，返回删除条数。
	DeletePluginSchedulesByPlugin(ctx context.Context, plugin string) (int64, error)
}
