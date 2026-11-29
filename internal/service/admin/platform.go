package admin

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/config"
)

const maxAgentNameLen = 100

// ListPlatformConfigs 列出全部受支持平台的连接配置视图（密钥已脱敏，含环境变量覆盖与就绪态）。
func (s *Service) ListPlatformConfigs(ctx context.Context) ([]entity.PlatformConfigView, error) {
	supported := entity.SupportedPlatforms()
	views := make([]entity.PlatformConfigView, 0, len(supported))
	for _, platform := range supported {
		cfg, err := s.ensurePlatformConfig(ctx, platform)
		if err != nil {
			return nil, err
		}
		views = append(views, s.buildPlatformConfigView(*cfg))
	}
	return views, nil
}

// GetPlatformConfig 查询指定平台的连接配置视图；非法平台返回 ValidationError。
func (s *Service) GetPlatformConfig(ctx context.Context, platform string) (*entity.PlatformConfigView, error) {
	cfg, err := s.ensurePlatformConfig(ctx, platform)
	if err != nil {
		return nil, err
	}
	view := s.buildPlatformConfigView(*cfg)
	return &view, nil
}

// UpdatePlatformConfig 校验并更新指定平台的连接配置；密钥留空保留库中原值，clear_* 显式清空。
func (s *Service) UpdatePlatformConfig(ctx context.Context, by string, in entity.PlatformConfigUpdate) (*entity.PlatformConfigUpdateResult, error) {
	platform := strings.TrimSpace(in.Platform)
	existing, err := s.ensurePlatformConfig(ctx, platform)
	if err != nil {
		return nil, err
	}

	next := *existing
	next.Platform = platform
	next.UpdatedAt = time.Now().Unix()

	switch platform {
	case entity.PlatformOneBot:
		selfID := strings.TrimSpace(in.SelfID)
		if selfID != "" && !isPositiveDigits(selfID) {
			return nil, entity.ValidationErrorf("onebot.self_id 必须为正整数 QQ 号")
		}
		wsURL := strings.TrimSpace(in.WsURL)
		if !isValidWebSocketURL(wsURL) {
			return nil, entity.ValidationErrorf("onebot.ws_url 非法（需为 ws:// 或 wss:// 地址且不含空白）")
		}
		token := strings.TrimSpace(in.AccessToken)
		if in.ClearAccessToken && token != "" {
			return nil, entity.ValidationErrorf("不能同时填写 access_token 与 clear_access_token=true")
		}
		nextToken := existing.OneBot.AccessToken
		if in.ClearAccessToken {
			nextToken = ""
		} else if token != "" {
			nextToken = token
		}
		next.OneBot = entity.OneBotPlatformConfig{
			SelfID:      selfID,
			WsURL:       wsURL,
			AccessToken: nextToken,
		}
	case entity.PlatformQQBot:
		appID := strings.TrimSpace(in.AppID)
		if strings.ContainsAny(appID, " \t\r\n") {
			return nil, entity.ValidationErrorf("qqbot.app_id 不能包含空白字符")
		}
		secret := strings.TrimSpace(in.ClientSecret)
		if in.ClearClientSecret && secret != "" {
			return nil, entity.ValidationErrorf("不能同时填写 client_secret 与 clear_client_secret=true")
		}
		nextSecret := existing.QQBot.ClientSecret
		if in.ClearClientSecret {
			nextSecret = ""
		} else if secret != "" {
			nextSecret = secret
		}
		next.QQBot = entity.QQBotPlatformConfig{
			AppID:        appID,
			ClientSecret: nextSecret,
			Sandbox:      in.Sandbox,
		}
	}

	if err := s.store.UpsertPlatformConfig(ctx, next); err != nil {
		return nil, err
	}
	s.audit(ctx, by, "platform_config", platform)

	restartRequired, err := s.isPlatformRestartRequired(ctx, platform)
	if err != nil {
		return nil, err
	}

	return &entity.PlatformConfigUpdateResult{
		Config:          s.buildPlatformConfigView(next),
		RestartRequired: restartRequired,
	}, nil
}

// ListAgentPlatforms 列出全部 Agent 平台绑定关系与各平台就绪状态。
func (s *Service) ListAgentPlatforms(ctx context.Context) (*entity.AgentPlatformList, error) {
	items, err := s.store.ListAgentPlatforms(ctx)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []entity.AgentPlatform{}
	}

	views, err := s.ListPlatformConfigs(ctx)
	if err != nil {
		return nil, err
	}
	readiness := make(map[string]bool, len(views))
	for _, v := range views {
		readiness[v.Platform] = v.Ready
	}

	return &entity.AgentPlatformList{
		Items:              items,
		SupportedPlatforms: entity.SupportedPlatforms(),
		PlatformReadiness:  readiness,
	}, nil
}

// GetAgentPlatform 查询指定 Agent 的平台绑定关系；agent 为空返回 ValidationError，未找到返回 ErrNotFound。
func (s *Service) GetAgentPlatform(ctx context.Context, agent string) (*entity.AgentPlatform, error) {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return nil, entity.ValidationErrorf("agent 不能为空")
	}
	return s.store.GetAgentPlatform(ctx, agent)
}

// SetAgentPlatform 更新或创建指定 Agent 的平台绑定；跨平台切换时单事务先清理未执行定时计划。
func (s *Service) SetAgentPlatform(ctx context.Context, by, agent, platform string) (*entity.AgentPlatformSetResult, error) {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return nil, entity.ValidationErrorf("agent 不能为空")
	}
	if utf8.RuneCountInString(agent) > maxAgentNameLen {
		return nil, entity.ValidationErrorf("agent 名称不能超过 %d 字符", maxAgentNameLen)
	}
	platform = strings.TrimSpace(platform)
	if !entity.IsSupportedPlatform(platform) {
		return nil, entity.ValidationErrorf("不支持的平台 %q（仅允许 %s）", platform, strings.Join(entity.SupportedPlatforms(), " 或 "))
	}

	sw, err := s.store.SwitchAgentPlatform(ctx, agent, platform)
	if err != nil {
		return nil, err
	}
	s.audit(ctx, by, "agent_platform", agent)

	restartRequired := sw.Changed || sw.Binding.ActivePlatform != sw.Binding.Platform
	if sw.Binding.ActivePlatform == "" {
		if activeAg, actErr := s.store.GetActiveAgent(ctx); actErr == nil && activeAg.Name != agent {
			restartRequired = false
		}
	}
	return &entity.AgentPlatformSetResult{
		Binding:          sw.Binding,
		ClearedSchedules: sw.ClearedSchedules,
		RestartRequired:  restartRequired,
	}, nil
}

func (s *Service) ensurePlatformConfig(ctx context.Context, platform string) (*entity.PlatformConfig, error) {
	platform = strings.TrimSpace(platform)
	if !entity.IsSupportedPlatform(platform) {
		return nil, entity.ValidationErrorf("不支持的平台 %q（仅允许 %s）", platform, strings.Join(entity.SupportedPlatforms(), " 或 "))
	}
	cfg, err := s.store.GetPlatformConfig(ctx, platform)
	if err == nil {
		return cfg, nil
	}
	if !errors.Is(err, entity.ErrNotFound) {
		return nil, err
	}

	seed := entity.PlatformConfig{Platform: platform}
	switch platform {
	case entity.PlatformOneBot:
		ob := s.seedOneBot
		ob.SelfID = strings.TrimSpace(ob.SelfID)
		ob.WsURL = strings.TrimSpace(ob.WsURL)
		ob.AccessToken = strings.TrimSpace(ob.AccessToken)
		if ob.WsURL == "" {
			ob.WsURL = config.DefaultWsURL
		}
		seed.OneBot = ob
	case entity.PlatformQQBot:
		qb := s.seedQQBot
		qb.AppID = strings.TrimSpace(qb.AppID)
		qb.ClientSecret = strings.TrimSpace(qb.ClientSecret)
		seed.QQBot = qb
	}

	if _, seedErr := s.store.SeedPlatformConfigIfNotExists(ctx, seed); seedErr != nil {
		return nil, seedErr
	}
	return s.store.GetPlatformConfig(ctx, platform)
}

func (s *Service) buildPlatformConfigView(cfg entity.PlatformConfig) entity.PlatformConfigView {
	missing := []string{}
	envOverridden := map[string]bool{}
	view := entity.PlatformConfigView{
		Platform:      cfg.Platform,
		MissingFields: missing,
		EnvOverridden: envOverridden,
		UpdatedAt:     cfg.UpdatedAt,
	}

	switch cfg.Platform {
	case entity.PlatformOneBot:
		ob := cfg.OneBot
		if envSelfID := s.lookupEnv(config.EnvSelfID); envSelfID != "" {
			ob.SelfID = envSelfID
			envOverridden["self_id"] = true
		}
		wsURL := strings.TrimSpace(ob.WsURL)
		if wsURL == "" {
			wsURL = config.DefaultWsURL
		}
		if !isValidWebSocketURL(wsURL) {
			missing = append(missing, "ws_url")
		}
		token := strings.TrimSpace(ob.AccessToken)
		view.MissingFields = missing
		view.Ready = len(missing) == 0
		view.OneBot = &entity.OneBotConfigView{
			SelfID:            strings.TrimSpace(ob.SelfID),
			WsURL:             wsURL,
			AccessTokenSet:    token != "",
			AccessTokenMasked: maskSecret(token),
		}
	case entity.PlatformQQBot:
		qb := cfg.QQBot
		if envAppID := s.lookupEnv(config.EnvQQBotAppID); envAppID != "" {
			qb.AppID = envAppID
			envOverridden["app_id"] = true
		}
		if envSecret := s.lookupEnv(config.EnvQQBotSecret); envSecret != "" {
			qb.ClientSecret = envSecret
			envOverridden["client_secret"] = true
		}
		appID := strings.TrimSpace(qb.AppID)
		secret := strings.TrimSpace(qb.ClientSecret)
		if appID == "" {
			missing = append(missing, "app_id")
		}
		if secret == "" {
			missing = append(missing, "client_secret")
		}
		view.MissingFields = missing
		view.Ready = len(missing) == 0
		view.QQBot = &entity.QQBotConfigView{
			AppID:              appID,
			ClientSecretSet:    secret != "",
			ClientSecretMasked: maskSecret(secret),
			Sandbox:            qb.Sandbox,
		}
	}
	return view
}

func (s *Service) isPlatformRestartRequired(ctx context.Context, platform string) (bool, error) {
	if s.runtimePlatform == platform {
		return true, nil
	}
	bindings, err := s.store.ListAgentPlatforms(ctx)
	if err != nil {
		return false, err
	}
	for _, b := range bindings {
		if b.Platform == platform || b.ActivePlatform == platform {
			return true, nil
		}
	}
	if s.runtimePlatform == "" && len(bindings) == 0 {
		return platform == entity.PlatformOneBot, nil
	}
	return false, nil
}

func (s *Service) lookupEnv(key string) string {
	fn := s.envLookup
	if fn == nil {
		fn = os.Getenv
	}
	return strings.TrimSpace(fn(key))
}

// maskSecret 对敏感凭证进行脱敏处理：空串返回空；长度 < 8 返回 "****"；长度 >= 8 保留前 3 后 4 位。
func maskSecret(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	runes := []rune(trimmed)
	if len(runes) < 8 {
		return "****"
	}
	return string(runes[:3]) + "****" + string(runes[len(runes)-4:])
}

func isValidWebSocketURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return false
	}
	u, err := url.Parse(trimmed)
	return err == nil && (u.Scheme == "ws" || u.Scheme == "wss") && u.Host != ""
}

func isPositiveDigits(raw string) bool {
	if raw == "" {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return false
		}
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	return err == nil && v > 0
}
