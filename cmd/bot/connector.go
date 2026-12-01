package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler"
	"plumebot/internal/infra/imagecache"
	"plumebot/internal/infra/onebot"
	"plumebot/internal/infra/qqbot"
	"plumebot/internal/service/agent"
	"plumebot/internal/service/event"
	"plumebot/internal/service/memory"
	"plumebot/internal/service/plugin"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
)

var supportedPlatforms = []string{
	entity.PlatformOneBot,
	entity.PlatformQQBot,
}

func isSupportedPlatform(platform string) bool {
	return slices.Contains(supportedPlatforms, platform)
}

// ManagedConnector 扩展 domain.Connector，支持两阶段事件处理器挂载。
type ManagedConnector interface {
	domain.Connector
	BindHandlers(msg *handler.MessageHandler, notice *handler.NoticeHandler)
}

// ConnectorDeps 聚合实例化连接器所需的依赖。
type ConnectorDeps struct {
	Config   config.Config
	DataDir  string
	Storage  domain.Storage
	ImgCache *imagecache.Cache
}

// ConnectorFactory 构造第一阶段连接器实例。
type ConnectorFactory func(ctx context.Context, deps ConnectorDeps) (ManagedConnector, error)

// ConnectorRegistry 维护平台标识到连接器工厂的映射。
type ConnectorRegistry struct {
	factories map[string]ConnectorFactory
}

func NewConnectorRegistry() *ConnectorRegistry {
	return &ConnectorRegistry{
		factories: make(map[string]ConnectorFactory),
	}
}

// Register 注册指定平台的连接器工厂。
func (r *ConnectorRegistry) Register(platform string, factory ConnectorFactory) error {
	name := strings.TrimSpace(platform)
	if name == "" {
		return errors.New("连接器平台名不能为空")
	}
	if factory == nil {
		return fmt.Errorf("连接器 %q 的构造工厂不能为空", name)
	}
	if _, exists := r.factories[name]; exists {
		return fmt.Errorf("连接器 %q 已重复注册", name)
	}
	r.factories[name] = factory
	return nil
}

// Platforms 返回按升序排列的已注册平台名列表。
func (r *ConnectorRegistry) Platforms() []string {
	out := make([]string, 0, len(r.factories))
	for k := range r.factories {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Build 按平台名实例化对应连接器。
func (r *ConnectorRegistry) Build(ctx context.Context, platform string, deps ConnectorDeps) (ManagedConnector, error) {
	name := strings.TrimSpace(platform)
	factory, ok := r.factories[name]
	if !ok {
		return nil, fmt.Errorf("未注册的平台连接器 %q（当前已注册: %s；如需切换绑定请执行 --bind-platform）", platform, strings.Join(r.Platforms(), ", "))
	}
	return factory(ctx, deps)
}

func newDefaultConnectorRegistry() (*ConnectorRegistry, error) {
	reg := NewConnectorRegistry()
	if err := reg.Register(entity.PlatformOneBot, func(_ context.Context, deps ConnectorDeps) (ManagedConnector, error) {
		return onebot.NewConnector(
			deps.Config.Onebot,
			deps.Config.Log.Level,
			deps.ImgCache,
			deps.Storage,
			deps.Config.Bot.SelfID,
		), nil
	}); err != nil {
		return nil, err
	}
	if err := reg.Register(entity.PlatformQQBot, func(_ context.Context, deps ConnectorDeps) (ManagedConnector, error) {
		return qqbot.New(deps.Config.QQBot, deps.DataDir, deps.Storage)
	}); err != nil {
		return nil, err
	}
	return reg, nil
}

// seedAndLoadPlatformConfigs 初始化平台配置表并叠加环境变量。
func seedAndLoadPlatformConfigs(ctx context.Context, store domain.Storage, cfg *config.Config) error {
	if store == nil || cfg == nil {
		return nil
	}

	raw := cfg.RawWithoutEnv()
	onebotWsURL := strings.TrimSpace(raw.Onebot.WsURL)
	if onebotWsURL == "" {
		onebotWsURL = config.DefaultWsURL
	}
	seeds := []entity.PlatformConfig{
		{
			Platform: entity.PlatformOneBot,
			OneBot: entity.OneBotPlatformConfig{
				SelfID:      strings.TrimSpace(raw.Bot.SelfID),
				WsURL:       onebotWsURL,
				AccessToken: strings.TrimSpace(raw.Onebot.AccessToken),
			},
		},
		{
			Platform: entity.PlatformQQBot,
			QQBot: entity.QQBotPlatformConfig{
				AppID:        strings.TrimSpace(raw.QQBot.AppID),
				ClientSecret: strings.TrimSpace(raw.QQBot.ClientSecret),
				Sandbox:      raw.QQBot.Sandbox,
			},
		},
	}

	for _, item := range seeds {
		seeded, err := store.SeedPlatformConfigIfNotExists(ctx, item)
		if err != nil {
			return fmt.Errorf("seed %s 平台配置失败: %w", item.Platform, err)
		}
		if seeded {
			logger.Info("已从配置文件无感导入平台连接配置", logger.S("platform", item.Platform))
		}
	}

	obCfg, err := store.GetPlatformConfig(ctx, entity.PlatformOneBot)
	if err != nil {
		return fmt.Errorf("读取 onebot 平台配置失败: %w", err)
	}
	qbCfg, err := store.GetPlatformConfig(ctx, entity.PlatformQQBot)
	if err != nil {
		return fmt.Errorf("读取 qqbot 平台配置失败: %w", err)
	}

	ob := obCfg.OneBot
	if strings.TrimSpace(ob.WsURL) == "" {
		ob.WsURL = config.DefaultWsURL
	}
	if envSelfID := strings.TrimSpace(os.Getenv(config.EnvSelfID)); envSelfID != "" {
		ob.SelfID = envSelfID
	}

	qb := qbCfg.QQBot
	if envAppID := strings.TrimSpace(os.Getenv(config.EnvQQBotAppID)); envAppID != "" {
		qb.AppID = envAppID
	}
	if envSecret := strings.TrimSpace(os.Getenv(config.EnvQQBotSecret)); envSecret != "" {
		qb.ClientSecret = envSecret
	}

	cfg.Bot.SelfID = ob.SelfID
	cfg.Onebot = config.OnebotConfig{
		WsURL:       ob.WsURL,
		AccessToken: ob.AccessToken,
	}
	cfg.QQBot = config.QQBotConfig{
		AppID:        qb.AppID,
		ClientSecret: qb.ClientSecret,
		Sandbox:      qb.Sandbox,
	}
	return nil
}

// peekAgentPlatform 只读解析启动期当前 Agent 的目标平台。
func peekAgentPlatform(ctx context.Context, store domain.Storage, agentName, cfgPlatform string) (platform string, fromDB bool, err error) {
	agentName = strings.TrimSpace(agentName)
	if agentName == "" {
		agentName = config.DefaultAgentName
	}
	cfgPlatform = strings.TrimSpace(cfgPlatform)

	existing, err := store.GetAgentPlatform(ctx, agentName)
	if errors.Is(err, entity.ErrNotFound) {
		initPlatform := cfgPlatform
		if initPlatform == "" {
			initPlatform = config.DefaultBotPlatform
		}
		if !isSupportedPlatform(initPlatform) {
			return "", false, fmt.Errorf("bot.platform 非法 %q（仅允许 %s）", initPlatform, strings.Join(supportedPlatforms, " 或 "))
		}
		return initPlatform, false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("读取 Agent 平台绑定失败: %w", err)
	}

	dbPlatform := strings.TrimSpace(existing.Platform)
	if !isSupportedPlatform(dbPlatform) {
		return "", false, fmt.Errorf("DB agent_platform 表中平台 %q 不受支持（仅允许 %s）", existing.Platform, strings.Join(supportedPlatforms, " 或 "))
	}
	if cfgPlatform != "" && cfgPlatform != dbPlatform {
		logger.Warn("Agent 平台绑定以 DB agent_platform 表为准，如需切换请使用 --bind-platform 或管理接口",
			logger.S("agent", agentName),
			logger.S("db_platform", dbPlatform),
			logger.S("config_platform", cfgPlatform))
	}
	return dbPlatform, true, nil
}

// activateAgentPlatform 在连接器校验通过后落库激活平台并清理残留定时计划。
func activateAgentPlatform(ctx context.Context, store domain.Storage, agentName, platform string) (seeded bool, clearedSchedules int64, err error) {
	agentName = strings.TrimSpace(agentName)
	if agentName == "" {
		agentName = config.DefaultAgentName
	}
	seeded, cleared, err := store.ActivateAgentPlatform(ctx, agentName, platform)
	if err != nil {
		return false, 0, fmt.Errorf("激活 Agent 平台绑定失败: %w", err)
	}
	if seeded {
		logger.Info("已 seed Agent 平台绑定",
			logger.S("agent", agentName),
			logger.S("platform", platform),
			logger.I64("cleared_schedules", cleared))
	} else if cleared > 0 {
		logger.Info("Agent 平台切换首次启动已生效，已兜底清理切换期间残留定时计划",
			logger.S("agent", agentName),
			logger.S("platform", platform),
			logger.I64("cleared_schedules", cleared))
	} else {
		logger.Info("Agent 平台绑定来自 DB agent_platform 表",
			logger.S("agent", agentName),
			logger.S("platform", platform))
	}
	return seeded, cleared, nil
}

// resolveAgentPlatform 解析并立即在存储层激活当前 Agent 绑定的平台。
func resolveAgentPlatform(ctx context.Context, store domain.Storage, agentName, cfgPlatform string) (platform string, seeded bool, clearedSchedules int64, err error) {
	platform, _, err = peekAgentPlatform(ctx, store, agentName, cfgPlatform)
	if err != nil {
		return "", false, 0, err
	}
	seeded, clearedSchedules, err = activateAgentPlatform(ctx, store, agentName, platform)
	if err != nil {
		return "", false, 0, err
	}
	return platform, seeded, clearedSchedules, nil
}

type platformBindResult struct {
	Agent            string
	PrevPlatform     string
	Platform         string
	HadRecord        bool
	Changed          bool
	ClearedSchedules int64
}

// switchAgentPlatform 在单事务内切换 Agent 绑定平台并按需清理未执行定时计划。
func switchAgentPlatform(ctx context.Context, store domain.Storage, agentName, targetPlatform string) (platformBindResult, error) {
	agentName = strings.TrimSpace(agentName)
	if agentName == "" {
		agentName = config.DefaultAgentName
	}
	target := strings.TrimSpace(targetPlatform)
	if !isSupportedPlatform(target) {
		return platformBindResult{}, fmt.Errorf("不支持的平台 %q（仅允许 %s）", targetPlatform, strings.Join(supportedPlatforms, " 或 "))
	}

	sw, err := store.SwitchAgentPlatform(ctx, agentName, target)
	if err != nil {
		return platformBindResult{}, fmt.Errorf("切换 Agent 平台绑定失败: %w", err)
	}

	return platformBindResult{
		Agent:            sw.Binding.Agent,
		PrevPlatform:     sw.PrevPlatform,
		Platform:         sw.Binding.Platform,
		HadRecord:        sw.HadRecord,
		Changed:          sw.Changed,
		ClearedSchedules: sw.ClearedSchedules,
	}, nil
}

// resolveAndWireConnector 解析目标平台、装配连接器并在成功后落库激活。
func resolveAndWireConnector(
	ctx context.Context,
	reg *ConnectorRegistry,
	agentName string,
	deps ConnectorDeps,
	scheduleStore domain.PluginScheduleStore,
	agentSvc *agent.AgentService,
	memorySvc *memory.MemoryService,
	pluginSvc *plugin.PluginService,
	controlSvc domain.Control,
	schedOpts event.SchedulerOptions,
) (ManagedConnector, *event.EventService, *event.PluginScheduler, error) {
	platform, _, err := peekAgentPlatform(ctx, deps.Storage, agentName, deps.Config.Bot.Platform)
	if err != nil {
		return nil, nil, nil, err
	}
	conn, eventSvc, scheduler, err := wireEventAndConnector(
		ctx,
		reg,
		platform,
		deps,
		scheduleStore,
		agentSvc,
		memorySvc,
		pluginSvc,
		controlSvc,
		schedOpts,
	)
	if err != nil {
		return nil, nil, nil, err
	}
	if _, _, err := activateAgentPlatform(ctx, deps.Storage, agentName, platform); err != nil {
		_ = conn.Close()
		return nil, nil, nil, err
	}
	return conn, eventSvc, scheduler, nil
}

// wireEventAndConnector 执行连接器与事件服务的两阶段无环装配。
func wireEventAndConnector(
	ctx context.Context,
	reg *ConnectorRegistry,
	platform string,
	deps ConnectorDeps,
	scheduleStore domain.PluginScheduleStore,
	agentSvc *agent.AgentService,
	memorySvc *memory.MemoryService,
	pluginSvc *plugin.PluginService,
	controlSvc domain.Control,
	schedOpts event.SchedulerOptions,
) (ManagedConnector, *event.EventService, *event.PluginScheduler, error) {
	conn, err := reg.Build(ctx, platform, deps)
	if err != nil {
		return nil, nil, nil, err
	}
	selfID := conn.SelfID()
	eventSvc := event.NewEventService(
		agentSvc,
		memorySvc,
		pluginSvc,
		controlSvc,
		deps.Config.Middleware,
		selfID,
		deps.Config.Bot.Name,
	)
	if selfID == "" {
		logger.Warn("连接器 self_id 未配置：窗口内 bot 消息将渲染为 user 角色，assistant 角色映射失效",
			logger.S("platform", conn.Platform()))
	}

	msgHandler := handler.NewMessageHandler(eventSvc)
	noticeHandler := handler.NewNoticeHandler(eventSvc)
	conn.BindHandlers(msgHandler, noticeHandler)

	var scheduler *event.PluginScheduler
	if scheduleStore != nil {
		scheduler = event.NewPluginScheduler(scheduleStore, pluginSvc, conn, eventSvc, schedOpts)
		eventSvc.SetScheduler(scheduler)
	}
	return conn, eventSvc, scheduler, nil
}

// drainRuntime 按依赖逆序关闭运行期入口与连接器。
func drainRuntime(
	webSrv *http.Server,
	scheduler interface{ Close() error },
	runCancel context.CancelFunc,
	runDone <-chan error,
	runAlreadyExited bool,
	conn domain.Connector,
) {
	var shutdownWeb func(context.Context) error
	if webSrv != nil {
		shutdownWeb = webSrv.Shutdown
	}
	drainRuntimeWithWeb(shutdownWeb, scheduler, runCancel, runDone, runAlreadyExited, conn)
}

func drainRuntimeWithWeb(
	shutdownWeb func(context.Context) error,
	scheduler interface{ Close() error },
	runCancel context.CancelFunc,
	runDone <-chan error,
	runAlreadyExited bool,
	conn domain.Connector,
) {
	if shutdownWeb != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), webShutdownTimeout)
		if err := shutdownWeb(shutdownCtx); err != nil {
			logger.Warn("web 服务优雅关闭超时/失败", logger.Err(err))
		}
		cancel()
	}
	if scheduler != nil {
		if err := scheduler.Close(); err != nil {
			logger.Warn("关闭插件定时调度器失败", logger.Err(err))
		}
	}
	if runCancel != nil {
		runCancel()
	}
	if !runAlreadyExited && runDone != nil {
		if err := <-runDone; err != nil {
			logger.Warn("平台连接器退出返回错误", logger.Err(err))
		}
	}
	if conn != nil {
		if err := conn.Close(); err != nil {
			logger.Warn("关闭平台连接器失败", logger.Err(err))
		}
	}
}
