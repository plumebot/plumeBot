package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"plumebot/internal/domain/entity"
)

// onebotConfigJSON 与 qqbotConfigJSON 仅用于 platform_configs.config_json 列持久化编解码，不暴露给领域实体。
type onebotConfigJSON struct {
	SelfID      string `json:"self_id"`
	WsURL       string `json:"ws_url"`
	AccessToken string `json:"access_token"`
}

type qqbotConfigJSON struct {
	AppID        string `json:"app_id"`
	ClientSecret string `json:"client_secret"`
	Sandbox      bool   `json:"sandbox"`
}

// GetPlatformConfig 按平台标识查询连接配置（首尾空白自动裁剪）；不存在时返回 entity.ErrNotFound。
func (s *Storage) GetPlatformConfig(ctx context.Context, platform string) (*entity.PlatformConfig, error) {
	platform = strings.TrimSpace(platform)
	if platform == "" {
		return nil, entity.ErrNotFound
	}
	row := s.db.QueryRowContext(ctx, sqlGetPlatformConfig, platform)

	var pc entity.PlatformConfig
	var rawJSON string
	if err := row.Scan(&pc.Platform, &rawJSON, &pc.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, entity.ErrNotFound
		}
		return nil, err
	}
	if err := unmarshalPlatformConfigJSON(pc.Platform, rawJSON, &pc); err != nil {
		return nil, err
	}
	return &pc, nil
}

// UpsertPlatformConfig 按平台标识幂等写入或更新连接配置；UpdatedAt <= 0 时自动填充当前 Unix 秒。
func (s *Storage) UpsertPlatformConfig(ctx context.Context, cfg entity.PlatformConfig) error {
	platform := strings.TrimSpace(cfg.Platform)
	if platform == "" {
		return errors.New("sqlite: platform 不能为空")
	}
	cfg.Platform = platform
	payload, err := marshalPlatformConfigJSON(cfg)
	if err != nil {
		return err
	}
	updatedAt := cfg.UpdatedAt
	if updatedAt <= 0 {
		updatedAt = time.Now().Unix()
	}
	_, err = s.db.ExecContext(ctx, sqlUpsertPlatformConfig, platform, payload, updatedAt)
	return err
}

// SeedPlatformConfigIfNotExists 当指定平台尚无持久化记录时写入初始配置；已有记录时幂等跳过并返回 seeded=false。
func (s *Storage) SeedPlatformConfigIfNotExists(ctx context.Context, cfg entity.PlatformConfig) (bool, error) {
	platform := strings.TrimSpace(cfg.Platform)
	if platform == "" {
		return false, errors.New("sqlite: platform 不能为空")
	}
	cfg.Platform = platform
	payload, err := marshalPlatformConfigJSON(cfg)
	if err != nil {
		return false, err
	}
	updatedAt := cfg.UpdatedAt
	if updatedAt <= 0 {
		updatedAt = time.Now().Unix()
	}
	res, err := s.db.ExecContext(ctx, sqlSeedPlatformConfig, platform, payload, updatedAt)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ListPlatformConfigs 列出全部已持久化的平台连接配置（按 platform 升序）。
func (s *Storage) ListPlatformConfigs(ctx context.Context) ([]entity.PlatformConfig, error) {
	rows, err := s.db.QueryContext(ctx, sqlListPlatformConfigs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]entity.PlatformConfig, 0)
	for rows.Next() {
		var pc entity.PlatformConfig
		var rawJSON string
		if err := rows.Scan(&pc.Platform, &rawJSON, &pc.UpdatedAt); err != nil {
			return nil, err
		}
		if err := unmarshalPlatformConfigJSON(pc.Platform, rawJSON, &pc); err != nil {
			return nil, err
		}
		out = append(out, pc)
	}
	return out, rows.Err()
}

func marshalPlatformConfigJSON(cfg entity.PlatformConfig) (string, error) {
	var raw []byte
	var err error
	switch cfg.Platform {
	case entity.PlatformOneBot:
		raw, err = json.Marshal(onebotConfigJSON{
			SelfID:      strings.TrimSpace(cfg.OneBot.SelfID),
			WsURL:       strings.TrimSpace(cfg.OneBot.WsURL),
			AccessToken: strings.TrimSpace(cfg.OneBot.AccessToken),
		})
	case entity.PlatformQQBot:
		raw, err = json.Marshal(qqbotConfigJSON{
			AppID:        strings.TrimSpace(cfg.QQBot.AppID),
			ClientSecret: strings.TrimSpace(cfg.QQBot.ClientSecret),
			Sandbox:      cfg.QQBot.Sandbox,
		})
	default:
		return "", fmt.Errorf("sqlite: 不支持的平台配置 %q", cfg.Platform)
	}
	if err != nil {
		return "", fmt.Errorf("sqlite: 序列化 %s 配置失败: %w", cfg.Platform, err)
	}
	return string(raw), nil
}

func unmarshalPlatformConfigJSON(platform, rawJSON string, pc *entity.PlatformConfig) error {
	trimmed := strings.TrimSpace(rawJSON)
	if trimmed == "" {
		return nil
	}
	switch platform {
	case entity.PlatformOneBot:
		var ob onebotConfigJSON
		if err := json.Unmarshal([]byte(trimmed), &ob); err != nil {
			return fmt.Errorf("sqlite: 解析 onebot 配置 JSON 失败: %w", err)
		}
		pc.OneBot = entity.OneBotPlatformConfig{
			SelfID:      ob.SelfID,
			WsURL:       ob.WsURL,
			AccessToken: ob.AccessToken,
		}
	case entity.PlatformQQBot:
		var qb qqbotConfigJSON
		if err := json.Unmarshal([]byte(trimmed), &qb); err != nil {
			return fmt.Errorf("sqlite: 解析 qqbot 配置 JSON 失败: %w", err)
		}
		pc.QQBot = entity.QQBotPlatformConfig{
			AppID:        qb.AppID,
			ClientSecret: qb.ClientSecret,
			Sandbox:      qb.Sandbox,
		}
	}
	return nil
}
