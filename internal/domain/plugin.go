package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// Plugin 执行外部子进程插件命令并返回声明式意图结果。
type Plugin interface {
	Execute(ctx context.Context, req entity.PluginRequest) (entity.PluginResult, error)
}

// PluginScheduleStore 提供插件定时计划的持久化接口。
type PluginScheduleStore interface {
	// UpsertPluginSchedule 新增或覆盖计划，新增超限时返回 entity.ErrScheduleLimit。
	UpsertPluginSchedule(ctx context.Context, sch entity.PluginSchedule, maxPerPlugin, maxPerGroup int) error
	DeletePluginSchedule(ctx context.Context, plugin, id string) error
	// ClaimDuePluginSchedule 原子认领并删除到期计划，已被取消或改期时返回 false。
	ClaimDuePluginSchedule(ctx context.Context, plugin, id string, fireAt int64) (bool, error)
	ListPluginSchedules(ctx context.Context) ([]entity.PluginSchedule, error)
	ListDuePluginSchedules(ctx context.Context, nowUnix int64) ([]entity.PluginSchedule, error)
	DeletePluginSchedulesByPlugin(ctx context.Context, plugin string) (int64, error)
}
