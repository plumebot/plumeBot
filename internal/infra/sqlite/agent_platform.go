package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"plumebot/internal/domain/entity"
)

func (s *Storage) GetAgentPlatform(ctx context.Context, agent string) (*entity.AgentPlatform, error) {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return nil, entity.ErrNotFound
	}
	row := s.db.QueryRowContext(ctx, sqlGetAgentPlatform, agent)

	var ap entity.AgentPlatform
	if err := row.Scan(&ap.Agent, &ap.Platform, &ap.ActivePlatform, &ap.PlatformConfig, &ap.ActivePlatformConfig, &ap.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, entity.ErrNotFound
		}
		return nil, err
	}
	return &ap, nil
}

func (s *Storage) UpsertAgentPlatform(ctx context.Context, binding entity.AgentPlatform) error {
	agent := strings.TrimSpace(binding.Agent)
	if agent == "" {
		return errors.New("sqlite: agent 不能为空")
	}
	platform := strings.TrimSpace(binding.Platform)
	if platform == "" {
		return errors.New("sqlite: platform 不能为空")
	}
	cfgName := strings.TrimSpace(binding.PlatformConfig)
	if cfgName == "" {
		cfgName = platform
	}
	active := strings.TrimSpace(binding.ActivePlatform)
	activeCfg := strings.TrimSpace(binding.ActivePlatformConfig)
	if activeCfg == "" && active != "" {
		activeCfg = active
	}
	updatedAt := binding.UpdatedAt
	if updatedAt <= 0 {
		updatedAt = time.Now().Unix()
	}
	_, err := s.db.ExecContext(ctx, sqlUpsertAgentPlatform, agent, platform, active, cfgName, activeCfg, updatedAt)
	return err
}

// resolvePlatformTargetTx 解析目标字符串（可为具名配置名或旧平台枚举）对应的 (platform, configName)。
func resolvePlatformTargetTx(ctx context.Context, tx *sql.Tx, target string) (platform, configName string, err error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", "", errors.New("sqlite: platform 不能为空")
	}
	var p, n, d string
	qErr := tx.QueryRowContext(ctx, sqlGetPlatformConfigMeta, target).Scan(&p, &n, &d)
	if qErr == nil {
		return strings.TrimSpace(p), strings.TrimSpace(n), nil
	}
	if !errors.Is(qErr, sql.ErrNoRows) {
		return "", "", qErr
	}
	return target, target, nil
}

// SwitchAgentPlatform 单事务切换目标平台或具名配置，跨配置变更时清理未执行定时计划。
func (s *Storage) SwitchAgentPlatform(ctx context.Context, agent, target string) (entity.AgentPlatformSwitch, error) {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return entity.AgentPlatformSwitch{}, errors.New("sqlite: agent 不能为空")
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return entity.AgentPlatformSwitch{}, errors.New("sqlite: platform 不能为空")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return entity.AgentPlatformSwitch{}, err
	}
	defer tx.Rollback()

	platform, cfgName, err := resolvePlatformTargetTx(ctx, tx, target)
	if err != nil {
		return entity.AgentPlatformSwitch{}, err
	}

	prevPlatform := entity.PlatformOneBot
	prevConfig := entity.PlatformOneBot
	activePlatform := ""
	activeConfig := ""
	hadRecord := false

	var existing entity.AgentPlatform
	qErr := tx.QueryRowContext(ctx, sqlGetAgentPlatform, agent).Scan(
		&existing.Agent, &existing.Platform, &existing.ActivePlatform, &existing.PlatformConfig, &existing.ActivePlatformConfig, &existing.UpdatedAt,
	)
	if qErr == nil {
		prevPlatform = strings.TrimSpace(existing.Platform)
		prevConfig = strings.TrimSpace(existing.PlatformConfig)
		if prevConfig == "" {
			prevConfig = prevPlatform
		}
		activePlatform = strings.TrimSpace(existing.ActivePlatform)
		activeConfig = strings.TrimSpace(existing.ActivePlatformConfig)
		if activeConfig == "" {
			activeConfig = activePlatform
		}
		hadRecord = true
	} else if !errors.Is(qErr, sql.ErrNoRows) {
		return entity.AgentPlatformSwitch{}, qErr
	}

	changed := cfgName != prevConfig || platform != prevPlatform
	shouldClear := changed
	if shouldClear && activeConfig == "" {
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
	if _, err := tx.ExecContext(ctx, sqlUpsertAgentPlatform, agent, platform, "", cfgName, "", now); err != nil {
		return entity.AgentPlatformSwitch{}, err
	}
	if err := tx.Commit(); err != nil {
		return entity.AgentPlatformSwitch{}, err
	}

	return entity.AgentPlatformSwitch{
		Binding: entity.AgentPlatform{
			Agent:                agent,
			Platform:             platform,
			ActivePlatform:       activePlatform,
			PlatformConfig:       cfgName,
			ActivePlatformConfig: activeConfig,
			UpdatedAt:            now,
		},
		PrevPlatform:       prevPlatform,
		PrevPlatformConfig: prevConfig,
		HadRecord:          hadRecord,
		Changed:            changed,
		ClearedSchedules:   cleared,
	}, nil
}

// ActivateAgentPlatform 启动阶段激活当前运行配置并兜底清理跨配置残留计划。
func (s *Storage) ActivateAgentPlatform(ctx context.Context, agent, target string) (seeded bool, clearedSchedules int64, err error) {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return false, 0, errors.New("sqlite: agent 不能为空")
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return false, 0, errors.New("sqlite: platform 不能为空")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, 0, err
	}
	defer tx.Rollback()

	platform, cfgName, err := resolvePlatformTargetTx(ctx, tx, target)
	if err != nil {
		return false, 0, err
	}

	var existing entity.AgentPlatform
	qErr := tx.QueryRowContext(ctx, sqlGetAgentPlatform, agent).Scan(
		&existing.Agent, &existing.Platform, &existing.ActivePlatform, &existing.PlatformConfig, &existing.ActivePlatformConfig, &existing.UpdatedAt,
	)
	if errors.Is(qErr, sql.ErrNoRows) {
		_, effectivePrevCfg := lookupAnyActivePlatform(ctx, tx)
		if effectivePrevCfg == "" {
			effectivePrevCfg = entity.PlatformOneBot
		}
		var cleared int64
		if effectivePrevCfg != cfgName {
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
		if _, err := tx.ExecContext(ctx, sqlUpsertAgentPlatform, agent, platform, platform, cfgName, cfgName, now); err != nil {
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
	prevActiveCfg := strings.TrimSpace(existing.ActivePlatformConfig)
	if prevActiveCfg == "" {
		prevActiveCfg = prevActive
	}
	effectivePrevCfg := prevActiveCfg
	if effectivePrevCfg == "" {
		_, effectivePrevCfg = lookupAnyActivePlatform(ctx, tx)
	}
	if effectivePrevCfg == "" {
		effectivePrevCfg = entity.PlatformOneBot
	}

	var cleared int64
	if effectivePrevCfg != cfgName {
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
	existingCfg := strings.TrimSpace(existing.PlatformConfig)
	if prevActive != platform || existingPlatform != platform || prevActiveCfg != cfgName || existingCfg != cfgName {
		updatedAt := existing.UpdatedAt
		if existingCfg != cfgName || existingPlatform != platform || updatedAt <= 0 {
			updatedAt = time.Now().Unix()
		}
		if _, err := tx.ExecContext(ctx, sqlSetActiveAgentPlatform, platform, platform, cfgName, cfgName, updatedAt, agent); err != nil {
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

func lookupAnyActivePlatform(ctx context.Context, tx *sql.Tx) (string, string) {
	var p, cfg string
	if err := tx.QueryRowContext(ctx, sqlGetAnyActivePlatform).Scan(&p, &cfg); err != nil {
		return "", ""
	}
	p = strings.TrimSpace(p)
	cfg = strings.TrimSpace(cfg)
	if cfg == "" {
		cfg = p
	}
	return p, cfg
}

func (s *Storage) ListAgentPlatforms(ctx context.Context) ([]entity.AgentPlatform, error) {
	rows, err := s.db.QueryContext(ctx, sqlListAgentPlatforms)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []entity.AgentPlatform
	for rows.Next() {
		var ap entity.AgentPlatform
		if err := rows.Scan(&ap.Agent, &ap.Platform, &ap.ActivePlatform, &ap.PlatformConfig, &ap.ActivePlatformConfig, &ap.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, ap)
	}
	return out, rows.Err()
}

func (s *Storage) DeleteAllPluginSchedules(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, sqlDeleteAllPluginSchedules)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
