package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
)

// 编译期校验：Storage 实现 domain.PluginScheduleStore。
var _ domain.PluginScheduleStore = (*Storage)(nil)

// UpsertPluginSchedule 创建或覆盖 (plugin, id) 定时计划；新增时在单事务内校验配额上限。
func (s *Storage) UpsertPluginSchedule(ctx context.Context, sch entity.PluginSchedule, maxPerPlugin, maxPerGroup int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, sqlExistsPluginSchedule, sch.Plugin, sch.ID).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		if maxPerPlugin > 0 {
			var count int
			if err := tx.QueryRowContext(ctx, sqlCountPluginSchedules, sch.Plugin).Scan(&count); err != nil {
				return err
			}
			if count >= maxPerPlugin {
				return fmt.Errorf("插件 %s 待执行计划已达上限 %d: %w", sch.Plugin, maxPerPlugin, entity.ErrScheduleLimit)
			}
		}
		if maxPerGroup > 0 {
			var groupCount int
			if err := tx.QueryRowContext(ctx, sqlCountPluginGroupSchedules, sch.Plugin, sch.GroupID).Scan(&groupCount); err != nil {
				return err
			}
			if groupCount >= maxPerGroup {
				return fmt.Errorf("插件 %s 在当前会话待执行计划已达上限 %d: %w", sch.Plugin, maxPerGroup, entity.ErrScheduleLimit)
			}
		}
	}

	if _, err := tx.ExecContext(ctx, sqlUpsertPluginSchedule,
		sch.Plugin, sch.ID, sch.FireAt, sch.GroupID, sch.UserID, sch.CreatedAt); err != nil {
		return err
	}
	return tx.Commit()
}

// DeletePluginSchedule 按 (plugin, id) 删除计划（幂等，不存在不报错）。
func (s *Storage) DeletePluginSchedule(ctx context.Context, plugin, id string) error {
	_, err := s.db.ExecContext(ctx, sqlDeletePluginSchedule, plugin, id)
	return err
}

// ClaimDuePluginSchedule 按 (plugin, id, fireAt) 原子认领并删除到期计划。
func (s *Storage) ClaimDuePluginSchedule(ctx context.Context, plugin, id string, fireAt int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, sqlClaimDuePluginSchedule, plugin, id, fireAt)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ListPluginSchedules 列出全部待执行计划（按 fire_at, plugin, id 升序）。
func (s *Storage) ListPluginSchedules(ctx context.Context) ([]entity.PluginSchedule, error) {
	rows, err := s.db.QueryContext(ctx, sqlListPluginSchedules)
	if err != nil {
		return nil, err
	}
	return scanPluginSchedules(rows)
}

// ListDuePluginSchedules 列出 fire_at <= nowUnix 的到期计划（按 fire_at, plugin, id 升序）。
func (s *Storage) ListDuePluginSchedules(ctx context.Context, nowUnix int64) ([]entity.PluginSchedule, error) {
	rows, err := s.db.QueryContext(ctx, sqlListDuePluginSchedules, nowUnix)
	if err != nil {
		return nil, err
	}
	return scanPluginSchedules(rows)
}

// DeletePluginSchedulesByPlugin 按插件名清理该插件全部待执行计划，返回删除条数。
func (s *Storage) DeletePluginSchedulesByPlugin(ctx context.Context, plugin string) (int64, error) {
	res, err := s.db.ExecContext(ctx, sqlDeletePluginSchedulesByPlugin, plugin)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func scanPluginSchedules(rows *sql.Rows) ([]entity.PluginSchedule, error) {
	defer rows.Close()
	var out []entity.PluginSchedule
	for rows.Next() {
		var sch entity.PluginSchedule
		if err := rows.Scan(&sch.Plugin, &sch.ID, &sch.FireAt, &sch.GroupID, &sch.UserID, &sch.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, sch)
	}
	return out, rows.Err()
}
