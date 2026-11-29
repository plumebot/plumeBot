package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"plumebot/internal/domain/entity"
)

// GetAgentPlatform 按绑定的 agent 名查询平台绑定关系（自动裁剪首尾空白）；不存在时返回 entity.ErrNotFound。
func (s *Storage) GetAgentPlatform(ctx context.Context, agent string) (*entity.AgentPlatform, error) {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return nil, entity.ErrNotFound
	}
	row := s.db.QueryRowContext(ctx, sqlGetAgentPlatform, agent)

	var ap entity.AgentPlatform
	if err := row.Scan(&ap.Agent, &ap.Platform, &ap.ActivePlatform, &ap.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, entity.ErrNotFound
		}
		return nil, err
	}
	return &ap, nil
}

// UpsertAgentPlatform 按 agent 幂等写入或更新平台绑定关系（Agent 与 Platform 须非空；UpdatedAt <= 0 时自动填充当前 Unix 秒）。
// 当 binding.ActivePlatform 为空且记录已存在时，保留库中既有的 active_platform 不被清空。
func (s *Storage) UpsertAgentPlatform(ctx context.Context, binding entity.AgentPlatform) error {
	agent := strings.TrimSpace(binding.Agent)
	if agent == "" {
		return errors.New("sqlite: agent 不能为空")
	}
	platform := strings.TrimSpace(binding.Platform)
	if platform == "" {
		return errors.New("sqlite: platform 不能为空")
	}
	active := strings.TrimSpace(binding.ActivePlatform)
	updatedAt := binding.UpdatedAt
	if updatedAt <= 0 {
		updatedAt = time.Now().Unix()
	}
	_, err := s.db.ExecContext(ctx, sqlUpsertAgentPlatform, agent, platform, active, updatedAt)
	return err
}

// SwitchAgentPlatform 在单事务内读取原绑定、跨平台变更时清空未执行定时计划并更新目标绑定平台。
// 更新时保留原 active_platform 不变，使运行期切换后至重启前若旧进程仍有写入，可在下次启动时由 ActivateAgentPlatform 兜底清理。
func (s *Storage) SwitchAgentPlatform(ctx context.Context, agent, platform string) (entity.AgentPlatformSwitch, error) {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return entity.AgentPlatformSwitch{}, errors.New("sqlite: agent 不能为空")
	}
	platform = strings.TrimSpace(platform)
	if platform == "" {
		return entity.AgentPlatformSwitch{}, errors.New("sqlite: platform 不能为空")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return entity.AgentPlatformSwitch{}, err
	}
	defer tx.Rollback()

	prevPlatform := entity.PlatformOneBot
	activePlatform := ""
	hadRecord := false

	var existing entity.AgentPlatform
	qErr := tx.QueryRowContext(ctx, sqlGetAgentPlatform, agent).Scan(
		&existing.Agent, &existing.Platform, &existing.ActivePlatform, &existing.UpdatedAt,
	)
	if qErr == nil {
		prevPlatform = strings.TrimSpace(existing.Platform)
		activePlatform = strings.TrimSpace(existing.ActivePlatform)
		hadRecord = true
	} else if !errors.Is(qErr, sql.ErrNoRows) {
		return entity.AgentPlatformSwitch{}, qErr
	}

	changed := platform != prevPlatform
	shouldClear := changed
	if shouldClear && activePlatform == "" {
		var agentCount int
		if err := tx.QueryRowContext(ctx, sqlCountAgents).Scan(&agentCount); err != nil {
			return entity.AgentPlatformSwitch{}, err
		}
		if agentCount > 0 {
			var isActive int
			if qErr := tx.QueryRowContext(ctx, sqlGetAgentIsActive, agent).Scan(&isActive); errors.Is(qErr, sql.ErrNoRows) || (qErr == nil && isActive != 1) {
				shouldClear = false
			} else if qErr != nil {
				return entity.AgentPlatformSwitch{}, qErr
			}
		}
	}
	var cleared int64
	if shouldClear {
		res, err := tx.ExecContext(ctx, sqlDeleteAllPluginSchedules)
		if err != nil {
			return entity.AgentPlatformSwitch{}, err
		}
		cleared, err = res.RowsAffected()
		if err != nil {
			return entity.AgentPlatformSwitch{}, err
		}
	}

	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, sqlUpsertAgentPlatform, agent, platform, "", now); err != nil {
		return entity.AgentPlatformSwitch{}, err
	}
	if err := tx.Commit(); err != nil {
		return entity.AgentPlatformSwitch{}, err
	}

	return entity.AgentPlatformSwitch{
		Binding: entity.AgentPlatform{
			Agent:          agent,
			Platform:       platform,
			ActivePlatform: activePlatform,
			UpdatedAt:      now,
		},
		PrevPlatform:     prevPlatform,
		HadRecord:        hadRecord,
		Changed:          changed,
		ClearedSchedules: cleared,
	}, nil
}

// ActivateAgentPlatform 在连接器第一阶段构造成功后单事务完成启动期激活：
//   - 若无记录：自动 seed (platform, active_platform=platform)，且非 onebot 初始平台自动清理历史未执行定时计划；
//   - 若已有记录：对比上次实际运行平台（active_platform 为空时按历史默认 onebot 对待）与当前生效平台，
//     不一致时二次兜底清理运行期切换至重启间残留的跨平台定时计划，并写入 active_platform=platform；
//   - 常规同平台重启（platform == active_platform）：零写入、零清理，保持原 updated_at 不变。
func (s *Storage) ActivateAgentPlatform(ctx context.Context, agent, platform string) (seeded bool, clearedSchedules int64, err error) {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return false, 0, errors.New("sqlite: agent 不能为空")
	}
	platform = strings.TrimSpace(platform)
	if platform == "" {
		return false, 0, errors.New("sqlite: platform 不能为空")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, 0, err
	}
	defer tx.Rollback()

	var existing entity.AgentPlatform
	qErr := tx.QueryRowContext(ctx, sqlGetAgentPlatform, agent).Scan(
		&existing.Agent, &existing.Platform, &existing.ActivePlatform, &existing.UpdatedAt,
	)
	if errors.Is(qErr, sql.ErrNoRows) {
		effectivePrevActive := lookupAnyActivePlatform(ctx, tx)
		if effectivePrevActive == "" {
			effectivePrevActive = entity.PlatformOneBot
		}
		var cleared int64
		if effectivePrevActive != platform {
			res, err := tx.ExecContext(ctx, sqlDeleteAllPluginSchedules)
			if err != nil {
				return false, 0, err
			}
			cleared, err = res.RowsAffected()
			if err != nil {
				return false, 0, err
			}
		}
		now := time.Now().Unix()
		if _, err := tx.ExecContext(ctx, sqlUpsertAgentPlatform, agent, platform, platform, now); err != nil {
			return false, 0, err
		}
		if _, err := tx.ExecContext(ctx, sqlClearOtherActivePlatforms, agent); err != nil {
			return false, 0, err
		}
		if err := tx.Commit(); err != nil {
			return false, 0, err
		}
		return true, cleared, nil
	}
	if qErr != nil {
		return false, 0, qErr
	}

	prevActive := strings.TrimSpace(existing.ActivePlatform)
	effectivePrevActive := prevActive
	if effectivePrevActive == "" {
		effectivePrevActive = lookupAnyActivePlatform(ctx, tx)
	}
	if effectivePrevActive == "" {
		effectivePrevActive = entity.PlatformOneBot
	}

	var cleared int64
	if effectivePrevActive != platform {
		res, err := tx.ExecContext(ctx, sqlDeleteAllPluginSchedules)
		if err != nil {
			return false, 0, err
		}
		cleared, err = res.RowsAffected()
		if err != nil {
			return false, 0, err
		}
	}

	existingPlatform := strings.TrimSpace(existing.Platform)
	if prevActive != platform || existingPlatform != platform {
		updatedAt := existing.UpdatedAt
		if existingPlatform != platform || updatedAt <= 0 {
			updatedAt = time.Now().Unix()
		}
		if _, err := tx.ExecContext(ctx, sqlSetActiveAgentPlatform, platform, platform, updatedAt, agent); err != nil {
			return false, 0, err
		}
	}
	if _, err := tx.ExecContext(ctx, sqlClearOtherActivePlatforms, agent); err != nil {
		return false, 0, err
	}

	if err := tx.Commit(); err != nil {
		return false, 0, err
	}
	return false, cleared, nil
}

func lookupAnyActivePlatform(ctx context.Context, tx *sql.Tx) string {
	var p string
	if err := tx.QueryRowContext(ctx, sqlGetAnyActivePlatform).Scan(&p); err != nil {
		return ""
	}
	return strings.TrimSpace(p)
}

// ListAgentPlatforms 列出全部 Agent 平台绑定关系（按 agent 升序）。
func (s *Storage) ListAgentPlatforms(ctx context.Context) ([]entity.AgentPlatform, error) {
	rows, err := s.db.QueryContext(ctx, sqlListAgentPlatforms)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []entity.AgentPlatform
	for rows.Next() {
		var ap entity.AgentPlatform
		if err := rows.Scan(&ap.Agent, &ap.Platform, &ap.ActivePlatform, &ap.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, ap)
	}
	return out, rows.Err()
}

// DeleteAllPluginSchedules 清空全部未执行的插件定时计划并返回清理条数（供平台绑定切换时消除跨平台残留计划）。
func (s *Storage) DeleteAllPluginSchedules(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, sqlDeleteAllPluginSchedules)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
