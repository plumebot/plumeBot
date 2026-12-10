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

type onebotConfigJSON struct {
	SelfID      string `json:"self_id"`
	WsURL       string `json:"ws_url"`
	AccessToken string `json:"access_token"`
	WebUIURL    string `json:"webui_url,omitempty"`
	WebUIToken  string `json:"webui_token,omitempty"`
}

type qqbotConfigJSON struct {
	AppID        string `json:"app_id"`
	ClientSecret string `json:"client_secret"`
	Sandbox      bool   `json:"sandbox"`
}

func (s *Storage) GetPlatformConfig(ctx context.Context, name string) (*entity.PlatformConfig, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, entity.ErrNotFound
	}
	row := s.db.QueryRowContext(ctx, sqlGetPlatformConfig, name)
	pc, err := scanPlatformConfig(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, entity.ErrNotFound
		}
		return nil, err
	}
	return &pc, nil
}

func (s *Storage) CreatePlatformConfig(ctx context.Context, cfg entity.PlatformConfig) error {
	norm, err := normalizePlatformConfig(cfg)
	if err != nil {
		return err
	}
	payload, err := marshalPlatformConfigJSON(norm)
	if err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, sqlExistsPlatformConfig, norm.Name).Scan(&exists); err != nil {
		return err
	}
	if exists == 1 {
		return entity.ConflictErrorf("平台配置 %q 已存在", norm.Name)
	}

	if _, err := tx.ExecContext(ctx, sqlInsertPlatformConfig,
		norm.Name, norm.DisplayName, norm.Platform, payload, norm.CreatedAt, norm.UpdatedAt,
	); err != nil {
		if isUniqueConstraint(err) {
			return entity.ConflictErrorf("平台配置 %q 已存在", norm.Name)
		}
		return err
	}
	return tx.Commit()
}

func (s *Storage) UpsertPlatformConfig(ctx context.Context, cfg entity.PlatformConfig) error {
	norm, err := normalizePlatformConfig(cfg)
	if err != nil {
		return err
	}
	payload, err := marshalPlatformConfigJSON(norm)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, sqlUpsertPlatformConfig,
		norm.Name, norm.DisplayName, norm.Platform, payload, norm.CreatedAt, norm.UpdatedAt,
	)
	return err
}

func (s *Storage) DeletePlatformConfig(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return entity.ErrNotFound
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, sqlExistsPlatformConfig, name).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return entity.ErrNotFound
	}

	refs, err := listPlatformConfigRefAgentsTx(ctx, tx, name)
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		return entity.ConflictErrorf("平台配置 %q 正被智能体引用，禁止删除（引用方：%s）", name, strings.Join(refs, "、"))
	}

	res, err := tx.ExecContext(ctx, sqlDeletePlatformConfig, name)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return entity.ErrNotFound
	}
	return tx.Commit()
}

func (s *Storage) ListPlatformConfigRefAgents(ctx context.Context, name string) ([]string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return []string{}, nil
	}
	return listPlatformConfigRefAgentsQuery(ctx, s.db, name)
}

func listPlatformConfigRefAgentsTx(ctx context.Context, tx *sql.Tx, name string) ([]string, error) {
	return listPlatformConfigRefAgentsQuery(ctx, tx, name)
}

type rowsQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func listPlatformConfigRefAgentsQuery(ctx context.Context, q rowsQuerier, name string) ([]string, error) {
	rows, err := q.QueryContext(ctx, sqlListAgentsReferencingPlatformConfig, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]string, 0)
	for rows.Next() {
		var agent string
		if err := rows.Scan(&agent); err != nil {
			return nil, err
		}
		out = append(out, agent)
	}
	return out, rows.Err()
}

func (s *Storage) SeedPlatformConfigIfNotExists(ctx context.Context, cfg entity.PlatformConfig) (bool, error) {
	norm, err := normalizePlatformConfig(cfg)
	if err != nil {
		return false, err
	}
	payload, err := marshalPlatformConfigJSON(norm)
	if err != nil {
		return false, err
	}
	res, err := s.db.ExecContext(ctx, sqlSeedPlatformConfig,
		norm.Name, norm.DisplayName, norm.Platform, payload, norm.CreatedAt, norm.UpdatedAt,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *Storage) ListPlatformConfigs(ctx context.Context) ([]entity.PlatformConfig, error) {
	rows, err := s.db.QueryContext(ctx, sqlListPlatformConfigs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]entity.PlatformConfig, 0)
	for rows.Next() {
		pc, err := scanPlatformConfig(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, pc)
	}
	return out, rows.Err()
}

func scanPlatformConfig(s rowScanner) (entity.PlatformConfig, error) {
	var pc entity.PlatformConfig
	var rawJSON string
	if err := s.Scan(&pc.Name, &pc.DisplayName, &pc.Platform, &rawJSON, &pc.CreatedAt, &pc.UpdatedAt); err != nil {
		return entity.PlatformConfig{}, err
	}
	if err := unmarshalPlatformConfigJSON(pc.Platform, rawJSON, &pc); err != nil {
		return entity.PlatformConfig{}, err
	}
	return pc, nil
}

func normalizePlatformConfig(cfg entity.PlatformConfig) (entity.PlatformConfig, error) {
	platform := strings.TrimSpace(cfg.Platform)
	if platform == "" {
		return entity.PlatformConfig{}, errors.New("sqlite: platform 不能为空")
	}
	if !entity.IsSupportedPlatform(platform) {
		return entity.PlatformConfig{}, fmt.Errorf("sqlite: 不支持的平台配置 %q", platform)
	}
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		name = platform
	}
	displayName := strings.TrimSpace(cfg.DisplayName)
	if displayName == "" {
		switch name {
		case entity.PlatformOneBot:
			displayName = "默认 OneBot (NapCat)"
		case entity.PlatformQQBot:
			displayName = "默认 QQ 官方机器人"
		default:
			displayName = name
		}
	}
	now := time.Now().Unix()
	updatedAt := cfg.UpdatedAt
	if updatedAt <= 0 {
		updatedAt = now
	}
	createdAt := cfg.CreatedAt
	if createdAt <= 0 {
		createdAt = updatedAt
	}
	cfg.Name = name
	cfg.DisplayName = displayName
	cfg.Platform = platform
	cfg.CreatedAt = createdAt
	cfg.UpdatedAt = updatedAt
	return cfg, nil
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
			WebUIURL:    strings.TrimSpace(cfg.OneBot.WebUIURL),
			WebUIToken:  strings.TrimSpace(cfg.OneBot.WebUIToken),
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
			WebUIURL:    ob.WebUIURL,
			WebUIToken:  ob.WebUIToken,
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
