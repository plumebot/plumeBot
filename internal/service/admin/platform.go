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

const (
	maxAgentNameLen          = 100
	maxPlatformConfigNameLen = 100
)

// ListPlatformConfigs 列出平台连接配置池视图及当前运行时配置标识。
func (s *Service) ListPlatformConfigs(ctx context.Context) (*entity.PlatformConfigList, error) {
	if err := s.ensurePlatformPoolSeeded(ctx); err != nil {
		return nil, err
	}
	items, err := s.store.ListPlatformConfigs(ctx)
	if err != nil {
		return nil, err
	}
	bindings, err := s.store.ListAgentPlatforms(ctx)
	if err != nil {
		return nil, err
	}
	boundMap := make(map[string][]string)
	for _, b := range bindings {
		cfgName := strings.TrimSpace(b.PlatformConfig)
		if cfgName == "" {
			cfgName = strings.TrimSpace(b.Platform)
		}
		if cfgName != "" {
			boundMap[cfgName] = append(boundMap[cfgName], b.Agent)
		}
	}

	rtCfg := s.resolveRuntimePlatformConfig(ctx)
	rtPlat := s.resolveRuntimePlatform(ctx)
	views := make([]entity.PlatformConfigView, 0, len(items))
	for _, item := range items {
		views = append(views, s.buildPlatformConfigView(item, rtCfg, boundMap[item.Name]))
	}
	return &entity.PlatformConfigList{
		Items:              views,
		RuntimeConfig:      rtCfg,
		RuntimePlatform:    rtPlat,
		SupportedPlatforms: entity.SupportedPlatforms(),
	}, nil
}

// GetPlatformConfig 查询指定具名连接配置视图。
func (s *Service) GetPlatformConfig(ctx context.Context, name string) (*entity.PlatformConfigView, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, entity.ValidationErrorf("配置名称不能为空")
	}
	if err := s.ensurePlatformPoolSeeded(ctx); err != nil {
		return nil, err
	}
	cfg, err := s.store.GetPlatformConfig(ctx, name)
	if err != nil {
		return nil, err
	}
	refs, err := s.store.ListPlatformConfigRefAgents(ctx, cfg.Name)
	if err != nil {
		return nil, err
	}
	view := s.buildPlatformConfigView(*cfg, s.resolveRuntimePlatformConfig(ctx), refs)
	return &view, nil
}

// CreatePlatformConfig 校验并新增具名平台连接配置。
func (s *Service) CreatePlatformConfig(ctx context.Context, by string, in entity.PlatformConfigUpdate) (*entity.PlatformConfigView, error) {
	if err := s.ensurePlatformPoolSeeded(ctx); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if err := validatePlatformConfigName(name); err != nil {
		return nil, err
	}
	platform := strings.TrimSpace(in.Platform)
	if !entity.IsSupportedPlatform(platform) {
		return nil, entity.ValidationErrorf("不支持的平台 %q（仅允许 %s）", platform, strings.Join(entity.SupportedPlatforms(), " 或 "))
	}

	displayName := strings.TrimSpace(in.DisplayName)
	if displayName == "" {
		displayName = name
	}
	if utf8.RuneCountInString(displayName) > maxPlatformConfigNameLen {
		return nil, entity.ValidationErrorf("display_name 不能超过 %d 字符", maxPlatformConfigNameLen)
	}

	now := time.Now().Unix()
	next := entity.PlatformConfig{
		Name:        name,
		DisplayName: displayName,
		Platform:    platform,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := applyPlatformUpdateFields(&next, nil, in); err != nil {
		return nil, err
	}

	if err := s.store.CreatePlatformConfig(ctx, next); err != nil {
		return nil, err
	}
	s.audit(ctx, by, "platform_config", name)

	stored, err := s.store.GetPlatformConfig(ctx, name)
	if err != nil {
		view := s.buildPlatformConfigView(next, s.resolveRuntimePlatformConfig(ctx), nil)
		return &view, nil
	}
	view := s.buildPlatformConfigView(*stored, s.resolveRuntimePlatformConfig(ctx), nil)
	return &view, nil
}

// UpdatePlatformConfig 校验并更新指定具名平台连接配置。
func (s *Service) UpdatePlatformConfig(ctx context.Context, by string, in entity.PlatformConfigUpdate) (*entity.PlatformConfigUpdateResult, error) {
	if err := s.ensurePlatformPoolSeeded(ctx); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = strings.TrimSpace(in.Platform)
	}
	if name == "" {
		return nil, entity.ValidationErrorf("配置名称不能为空")
	}

	existing, err := s.store.GetPlatformConfig(ctx, name)
	if err != nil {
		return nil, err
	}
	if reqPlat := strings.TrimSpace(in.Platform); reqPlat != "" && reqPlat != existing.Platform {
		return nil, entity.ValidationErrorf("不允许修改已有配置 %q 的平台类型", name)
	}

	next := *existing
	if trimmedDisp := strings.TrimSpace(in.DisplayName); trimmedDisp != "" {
		if utf8.RuneCountInString(trimmedDisp) > maxPlatformConfigNameLen {
			return nil, entity.ValidationErrorf("display_name 不能超过 %d 字符", maxPlatformConfigNameLen)
		}
		next.DisplayName = trimmedDisp
	}
	next.UpdatedAt = time.Now().Unix()
	if err := applyPlatformUpdateFields(&next, existing, in); err != nil {
		return nil, err
	}

	if err := s.store.UpsertPlatformConfig(ctx, next); err != nil {
		return nil, err
	}
	s.audit(ctx, by, "platform_config", name)

	restartRequired, err := s.isPlatformConfigRestartRequired(ctx, name)
	if err != nil {
		return nil, err
	}
	refs, _ := s.store.ListPlatformConfigRefAgents(ctx, name)
	return &entity.PlatformConfigUpdateResult{
		Config:          s.buildPlatformConfigView(next, s.resolveRuntimePlatformConfig(ctx), refs),
		RestartRequired: restartRequired,
	}, nil
}

// DeletePlatformConfig 删除未被引用的非运行中平台连接配置。
func (s *Service) DeletePlatformConfig(ctx context.Context, by, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return entity.ValidationErrorf("配置名称不能为空")
	}
	if rtCfg := s.resolveRuntimePlatformConfig(ctx); rtCfg != "" && rtCfg == name {
		return entity.ConflictErrorf("平台配置 %q 正在运行中，禁止删除", name)
	}
	if err := s.store.DeletePlatformConfig(ctx, name); err != nil {
		return err
	}
	s.audit(ctx, by, "platform_config", name)
	return nil
}

// ListAgentPlatforms 列出全部 Agent 平台绑定关系与各平台/配置就绪状态。
func (s *Service) ListAgentPlatforms(ctx context.Context) (*entity.AgentPlatformList, error) {
	items, err := s.store.ListAgentPlatforms(ctx)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []entity.AgentPlatform{}
	}

	list, err := s.ListPlatformConfigs(ctx)
	if err != nil {
		return nil, err
	}
	platReadiness := make(map[string]bool)
	cfgReadiness := make(map[string]bool, len(list.Items))
	for _, v := range list.Items {
		cfgReadiness[v.Name] = v.Ready
		if v.Ready {
			platReadiness[v.Platform] = true
		} else if _, exists := platReadiness[v.Platform]; !exists {
			platReadiness[v.Platform] = false
		}
	}

	return &entity.AgentPlatformList{
		Items:              items,
		SupportedPlatforms: entity.SupportedPlatforms(),
		PlatformReadiness:  platReadiness,
		ConfigReadiness:    cfgReadiness,
	}, nil
}

// GetAgentPlatform 查询指定 Agent 的平台绑定关系。
func (s *Service) GetAgentPlatform(ctx context.Context, agent string) (*entity.AgentPlatform, error) {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return nil, entity.ValidationErrorf("agent 不能为空")
	}
	return s.store.GetAgentPlatform(ctx, agent)
}

// SetAgentPlatform 更新或创建指定 Agent 的平台/配置绑定，跨配置切换时清理未执行定时计划。
func (s *Service) SetAgentPlatform(ctx context.Context, by, agent, target string) (*entity.AgentPlatformSetResult, error) {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return nil, entity.ValidationErrorf("agent 不能为空")
	}
	if utf8.RuneCountInString(agent) > maxAgentNameLen {
		return nil, entity.ValidationErrorf("agent 名称不能超过 %d 字符", maxAgentNameLen)
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, entity.ValidationErrorf("platform 或 platform_config 不能为空")
	}
	if err := s.ensurePlatformPoolSeeded(ctx); err != nil {
		return nil, err
	}
	if _, err := s.store.GetPlatformConfig(ctx, target); errors.Is(err, entity.ErrNotFound) {
		if !entity.IsSupportedPlatform(target) {
			return nil, entity.ValidationErrorf("平台配置 %q 不存在", target)
		}
	} else if err != nil {
		return nil, err
	}

	sw, err := s.store.SwitchAgentPlatform(ctx, agent, target)
	if err != nil {
		return nil, err
	}
	s.audit(ctx, by, "agent_platform", agent)

	targetCfg := strings.TrimSpace(sw.Binding.PlatformConfig)
	if targetCfg == "" {
		targetCfg = sw.Binding.Platform
	}
	activeCfg := strings.TrimSpace(sw.Binding.ActivePlatformConfig)
	if activeCfg == "" {
		activeCfg = sw.Binding.ActivePlatform
	}
	restartRequired := sw.Changed || activeCfg != targetCfg
	if activeCfg == "" {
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

func (s *Service) ensurePlatformPoolSeeded(ctx context.Context) error {
	existing, err := s.store.ListPlatformConfigs(ctx)
	if err != nil {
		return err
	}
	if len(existing) > 0 {
		return nil
	}

	ob := s.seedOneBot
	ob.SelfID = strings.TrimSpace(ob.SelfID)
	ob.WsURL = strings.TrimSpace(ob.WsURL)
	ob.AccessToken = strings.TrimSpace(ob.AccessToken)
	ob.WebUIURL = strings.TrimSpace(ob.WebUIURL)
	ob.WebUIToken = strings.TrimSpace(ob.WebUIToken)
	if ob.WsURL == "" {
		ob.WsURL = config.DefaultWsURL
	}

	qb := s.seedQQBot
	qb.AppID = strings.TrimSpace(qb.AppID)
	qb.ClientSecret = strings.TrimSpace(qb.ClientSecret)

	now := time.Now().Unix()
	seeds := []entity.PlatformConfig{
		{
			Name:        entity.PlatformOneBot,
			DisplayName: "默认 OneBot (NapCat)",
			Platform:    entity.PlatformOneBot,
			OneBot:      ob,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
		{
			Name:        entity.PlatformQQBot,
			DisplayName: "默认 QQ 官方机器人",
			Platform:    entity.PlatformQQBot,
			QQBot:       qb,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
	}
	for _, seed := range seeds {
		if _, err := s.store.SeedPlatformConfigIfNotExists(ctx, seed); err != nil {
			return err
		}
	}
	return nil
}

func applyPlatformUpdateFields(next *entity.PlatformConfig, existing *entity.PlatformConfig, in entity.PlatformConfigUpdate) error {
	switch next.Platform {
	case entity.PlatformOneBot:
		selfID := strings.TrimSpace(in.SelfID)
		if selfID != "" && !isPositiveDigits(selfID) {
			return entity.ValidationErrorf("onebot.self_id 必须为正整数 QQ 号")
		}
		wsURL := strings.TrimSpace(in.WsURL)
		if wsURL == "" && existing == nil {
			wsURL = config.DefaultWsURL
		}
		if !isValidWebSocketURL(wsURL) {
			return entity.ValidationErrorf("onebot.ws_url 非法（需为 ws:// 或 wss:// 地址且不含空白）")
		}
		token := strings.TrimSpace(in.AccessToken)
		if in.ClearAccessToken && token != "" {
			return entity.ValidationErrorf("不能同时填写 access_token 与 clear_access_token=true")
		}
		var nextToken string
		if existing != nil {
			nextToken = existing.OneBot.AccessToken
		}
		if in.ClearAccessToken {
			nextToken = ""
		} else if token != "" {
			nextToken = token
		}

		webuiURL := strings.TrimSpace(in.WebUIURL)
		if webuiURL != "" && !isValidHTTPURL(webuiURL) {
			return entity.ValidationErrorf("onebot.webui_url 非法（需为 http:// 或 https:// 地址且不含空白）")
		}
		webuiToken := strings.TrimSpace(in.WebUIToken)
		if in.ClearWebUIToken && webuiToken != "" {
			return entity.ValidationErrorf("不能同时填写 webui_token 与 clear_webui_token=true")
		}
		var nextWebUIToken string
		if existing != nil {
			nextWebUIToken = existing.OneBot.WebUIToken
		}
		if in.ClearWebUIToken {
			nextWebUIToken = ""
		} else if webuiToken != "" {
			nextWebUIToken = webuiToken
		}

		next.OneBot = entity.OneBotPlatformConfig{
			SelfID:      selfID,
			WsURL:       wsURL,
			AccessToken: nextToken,
			WebUIURL:    webuiURL,
			WebUIToken:  nextWebUIToken,
		}
	case entity.PlatformQQBot:
		appID := strings.TrimSpace(in.AppID)
		if strings.ContainsAny(appID, " \t\r\n") {
			return entity.ValidationErrorf("qqbot.app_id 不能包含空白字符")
		}
		secret := strings.TrimSpace(in.ClientSecret)
		if in.ClearClientSecret && secret != "" {
			return entity.ValidationErrorf("不能同时填写 client_secret 与 clear_client_secret=true")
		}
		var nextSecret string
		if existing != nil {
			nextSecret = existing.QQBot.ClientSecret
		}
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
	return nil
}

func validatePlatformConfigName(name string) error {
	if name == "" {
		return entity.ValidationErrorf("配置名称不能为空")
	}
	if utf8.RuneCountInString(name) > maxPlatformConfigNameLen {
		return entity.ValidationErrorf("配置名称不能超过 %d 字符", maxPlatformConfigNameLen)
	}
	if strings.ContainsAny(name, " \t\r\n/") {
		return entity.ValidationErrorf("配置名称不能包含空白或 '/'")
	}
	return nil
}

func (s *Service) buildPlatformConfigView(cfg entity.PlatformConfig, runtimeConfig string, boundAgents []string) entity.PlatformConfigView {
	missing := []string{}
	envOverridden := map[string]bool{}
	if boundAgents == nil {
		boundAgents = []string{}
	}
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		name = cfg.Platform
	}
	displayName := strings.TrimSpace(cfg.DisplayName)
	if displayName == "" {
		displayName = name
	}

	view := entity.PlatformConfigView{
		Name:          name,
		DisplayName:   displayName,
		Platform:      cfg.Platform,
		IsRunning:     runtimeConfig != "" && runtimeConfig == name,
		BoundAgents:   append([]string(nil), boundAgents...),
		MissingFields: missing,
		EnvOverridden: envOverridden,
		CreatedAt:     cfg.CreatedAt,
		UpdatedAt:     cfg.UpdatedAt,
	}

	switch cfg.Platform {
	case entity.PlatformOneBot:
		ob := cfg.OneBot
		if envSelfID, _ := config.LookupPlatformConfigEnv(config.EnvSelfIDPrefix, name, config.EnvSelfID, entity.PlatformOneBot, s.lookupEnv); envSelfID != "" {
			ob.SelfID = envSelfID
			envOverridden["self_id"] = true
		}
		if envToken, _ := config.LookupPlatformConfigEnv(config.EnvOneBotTokenPrefix, name, "", "", s.lookupEnv); envToken != "" {
			ob.AccessToken = envToken
			envOverridden["access_token"] = true
		}
		if envWUToken, _ := config.LookupPlatformConfigEnv(config.EnvOneBotWebUITokenPrefix, name, "", "", s.lookupEnv); envWUToken != "" {
			ob.WebUIToken = envWUToken
			envOverridden["webui_token"] = true
		}
		wsURL := strings.TrimSpace(ob.WsURL)
		if wsURL == "" {
			wsURL = config.DefaultWsURL
		}
		if !isValidWebSocketURL(wsURL) {
			missing = append(missing, "ws_url")
		}
		token := strings.TrimSpace(ob.AccessToken)
		wuToken := strings.TrimSpace(ob.WebUIToken)
		view.MissingFields = missing
		view.Ready = len(missing) == 0
		view.OneBot = &entity.OneBotConfigView{
			SelfID:            strings.TrimSpace(ob.SelfID),
			WsURL:             wsURL,
			AccessTokenSet:    token != "",
			AccessTokenMasked: maskSecret(token),
			WebUIURL:          strings.TrimSpace(ob.WebUIURL),
			WebUITokenSet:     wuToken != "",
			WebUITokenMasked:  maskSecret(wuToken),
		}
	case entity.PlatformQQBot:
		qb := cfg.QQBot
		if envAppID, _ := config.LookupPlatformConfigEnv(config.EnvQQBotAppIDPrefix, name, config.EnvQQBotAppID, entity.PlatformQQBot, s.lookupEnv); envAppID != "" {
			qb.AppID = envAppID
			envOverridden["app_id"] = true
		}
		if envSecret, _ := config.LookupPlatformConfigEnv(config.EnvQQBotSecretPrefix, name, config.EnvQQBotSecret, entity.PlatformQQBot, s.lookupEnv); envSecret != "" {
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

func (s *Service) isPlatformConfigRestartRequired(ctx context.Context, configName string) (bool, error) {
	if rtCfg := s.resolveRuntimePlatformConfig(ctx); rtCfg != "" && rtCfg == configName {
		return true, nil
	}
	bindings, err := s.store.ListAgentPlatforms(ctx)
	if err != nil {
		return false, err
	}
	for _, b := range bindings {
		targetCfg := strings.TrimSpace(b.PlatformConfig)
		if targetCfg == "" {
			targetCfg = b.Platform
		}
		activeCfg := strings.TrimSpace(b.ActivePlatformConfig)
		if activeCfg == "" {
			activeCfg = b.ActivePlatform
		}
		if targetCfg == configName || activeCfg == configName {
			return true, nil
		}
	}
	if s.resolveRuntimePlatformConfig(ctx) == "" && len(bindings) == 0 {
		return configName == entity.PlatformOneBot, nil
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
