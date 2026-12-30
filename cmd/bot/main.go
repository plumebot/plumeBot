package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	sdkplugin "github.com/plumebot/plumebot-sdk/plugin"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler/web"
	"plumebot/internal/infra/ai"
	"plumebot/internal/infra/ai/tools"
	"plumebot/internal/infra/imagecache"
	"plumebot/internal/infra/logfile"
	"plumebot/internal/infra/qqbot"
	"plumebot/internal/infra/sqlite"
	"plumebot/internal/infra/sysmetrics"
	"plumebot/internal/infra/updater"
	"plumebot/internal/service/admin"
	"plumebot/internal/service/agent"
	"plumebot/internal/service/control"
	"plumebot/internal/service/event"
	logsvc "plumebot/internal/service/log"
	"plumebot/internal/service/memory"
	metricssvc "plumebot/internal/service/metrics"
	"plumebot/internal/service/plugin"
	updatesvc "plumebot/internal/service/update"
	"plumebot/pkg/config"
	"plumebot/pkg/jwt"
	"plumebot/pkg/logger"
	"plumebot/pkg/version"
)

func main() {
	if handled, code := handleCLI(os.Args[1:], os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}

	// 先以默认级别初始化日志，待配置加载完成后再更新级别。
	logger.Init(logger.Config{})
	updater.CleanupOldExecutable()

	shouldRestart, exePath := run()
	logger.Sync()

	if shouldRestart {
		if err := updater.ExecRestart(exePath, os.Args, os.Environ()); err != nil {
			fmt.Fprintf(os.Stderr, "自动重启失败: %v\n", err)
			os.Exit(1)
		}
	}
}

const (
	envConfigPath = "PLUMEBOT_CONFIG_PATH"
	envDataDir    = "PLUMEBOT_DATA_DIR"
	envPluginsDir = "PLUMEBOT_PLUGINS_DIR"
)

func resolveConfigPath() string {
	if v := strings.TrimSpace(os.Getenv(envConfigPath)); v != "" {
		return v
	}
	return "config.yaml"
}

func resolveDataDir() string {
	if v := strings.TrimSpace(os.Getenv(envDataDir)); v != "" {
		return v
	}
	return "data"
}

func resolvePluginsDir() string {
	if v := strings.TrimSpace(os.Getenv(envPluginsDir)); v != "" {
		return v
	}
	return "./plugins"
}

// run 执行主程序生命周期，返回退出后是否需要拉起新版进程。
func run() (bool, string) {
	configPath := resolveConfigPath()
	dataDir := resolveDataDir()
	pluginsDir := resolvePluginsDir()
	cfg, err := config.LoadWithUpdateCheck(configPath, dataDir)
	if err != nil {
		logger.Fatal("加载配置失败", logger.Err(err))
	}
	if err := config.Validate(cfg); err != nil {
		logger.Fatal("配置校验失败", logger.Err(err))
	}
	logger.SetLevel(cfg.Log.Level)
	updater.CleanupWebResiduals(cfg.Admin.WebDir)

	ctx := context.Background()
	toolsRegistry := ai.NewToolsRegistry()
	llmRegistry := ai.NewRegistry()
	if err := llmRegistry.Register(config.DefaultLLMProvider, ai.NewOpenAIFactory(toolsRegistry)); err != nil {
		logger.Fatal("注册 LLM provider 失败", logger.Err(err))
	}
	storageInfra, err := sqlite.Open(dataDir)
	if err != nil {
		logger.Fatal("打开 SQLite 失败", logger.Err(err))
	}
	defer storageInfra.Close()

	rawSeedCfg := cfg.RawWithoutEnv()
	if err := seedAndLoadPlatformConfigs(ctx, storageInfra, cfg); err != nil {
		logger.Fatal("初始化平台连接配置失败", logger.Err(err))
	}
	activeAgent, baseModelCfg, err := seedAndLoadLLMAndAgent(ctx, storageInfra, cfg)
	if err != nil {
		logger.Fatal("初始化 LLM 与 Agent 配置失败", logger.Err(err))
	}
	imgCache := imagecache.New(dataDir)
	pruneImageCacheOnStart(imgCache)

	memTools := tools.NewMemoryTools(storageInfra)
	if err := toolsRegistry.Register("store_fact", memTools.StoreFact()); err != nil {
		logger.Fatal("注册 store_fact 失败", logger.Err(err))
	}
	if err := toolsRegistry.Register("learn_jargon", memTools.LearnJargon()); err != nil {
		logger.Fatal("注册 learn_jargon 失败", logger.Err(err))
	}
	if err := toolsRegistry.Register("forget_fact", memTools.ForgetFact()); err != nil {
		logger.Fatal("注册 forget_fact 失败", logger.Err(err))
	}

	recallCtrl := newRecallRuntimeController(ctx, storageInfra, storageInfra, *cfg)
	if err := toolsRegistry.Register("recall_memory", tools.NewRecallTool(recallCtrl.Recaller()).Tool()); err != nil {
		logger.Fatal("注册 recall_memory 失败", logger.Err(err))
	}
	defer func() {
		if err := recallCtrl.Close(); err != nil {
			logger.Warn("关闭记忆召回索引器失败", logger.Err(err))
		}
	}()
	gmTools := tools.NewGroupTools()
	if err := toolsRegistry.Register("group_mute", gmTools.GroupMute()); err != nil {
		logger.Fatal("注册 group_mute 失败", logger.Err(err))
	}
	if err := toolsRegistry.Register("group_unmute", gmTools.GroupUnmute()); err != nil {
		logger.Fatal("注册 group_unmute 失败", logger.Err(err))
	}
	if err := toolsRegistry.Register("group_kick", gmTools.GroupKick()); err != nil {
		logger.Fatal("注册 group_kick 失败", logger.Err(err))
	}
	if err := toolsRegistry.Register("group_set_card", gmTools.GroupSetCard()); err != nil {
		logger.Fatal("注册 group_set_card 失败", logger.Err(err))
	}
	logger.Info("工具注册完成",
		logger.S("registered", strings.Join(toolsRegistry.Names(), ",")),
		logger.I("enabled", len(cfg.Tools.Enabled)))

	agentName := strings.TrimSpace(activeAgent.Name)
	if agentName == "" {
		agentName = config.DefaultAgentName
	}
	personaFound := true
	if _, err := storageInfra.GetPersonaByAgent(ctx, agentName); errors.Is(err, entity.ErrNotFound) {
		personaFound = false
		prompt := activeAgent.SystemPrompt
		if prompt == "" {
			prompt = rawSeedCfg.Agent.SystemPrompt
		}
		if prompt == "" {
			prompt = config.DefaultSystemPrompt
		}
		if _, err := storageInfra.InsertPersona(ctx, entity.Persona{Agent: agentName, Name: activeAgent.DisplayName, SystemPrompt: prompt}); err != nil {
			logger.Fatal("seed 默认人格模板失败", logger.Err(err))
		}
	} else if err != nil {
		logger.Fatal("加载人格模板失败", logger.Err(err))
	}
	if personaFound {
		logger.Info("已加载数据库人格配置", logger.S("agent", agentName))
	} else {
		logger.Info("已初始化默认人格配置", logger.S("agent", agentName))
	}

	// 人格由记忆组装按需查询，清空指令避免重复注入。
	defaultPersona := rawSeedCfg.Agent.SystemPrompt
	if defaultPersona == "" {
		defaultPersona = config.DefaultSystemPrompt
	}
	cfg.Agent.SystemPrompt = ""
	baseModelCfg.Agent.SystemPrompt = ""

	agentInfra, err := llmRegistry.NewAgent(ctx, *cfg)
	if err != nil {
		logger.Fatal("初始化 LLM Agent 失败", logger.Err(err))
	}
	chat, _ := cfg.LLM.ChatEntry()
	logger.Info("对话 Agent 已构建", logger.S("agent", agentName), logger.S("model", chat.Model))
	summarizerInfra, err := ai.NewSummarizer(ctx, baseModelCfg)
	if err != nil {
		logger.Fatal("初始化摘要器失败", logger.Err(err))
	}
	logger.Info("摘要器已构建", logger.S("model", chat.Model))
	var describerInfra domain.MediaDescriber
	if vision, ok := baseModelCfg.LLM.VisionEntry(); ok {
		describerInfra, err = ai.NewMediaDescriber(ctx, baseModelCfg)
		if err != nil {
			logger.Fatal("初始化图片描述器失败", logger.Err(err))
		}
		logger.Info("图片描述器已构建", logger.S("model", vision.Model))
	} else if baseModelCfg.LLM.VisionModel != "" {
		logger.Warn("视觉模型配置未匹配模型列表，图片描述已关闭",
			logger.S("vision_model", baseModelCfg.LLM.VisionModel))
	}
	pluginSvc := plugin.NewPluginService(func(exePath string) (plugin.PluginClient, error) {
		return sdkplugin.NewClient(exePath)
	})
	if err := pluginSvc.Discover(pluginsDir); err != nil {
		logger.Warn("插件发现失败", logger.Err(err))
	}
	defer pluginSvc.Close()

	agentProxy := newSwappableAgent(agentInfra)
	summarizerProxy := newSwappableSummarizer(summarizerInfra)
	connectorRegistry, err := newDefaultConnectorRegistry()
	if err != nil {
		logger.Fatal("初始化连接器注册表失败", logger.Err(err))
	}

	agentSvc := agent.NewAgentService(agentProxy)
	memorySvc := memory.NewMemoryService(
		memory.NewWindow(), storageInfra, summarizerProxy,
		memory.BuilderConfig{
			Prompt:         cfg.LLM.Prompt,
			AgentName:      agentName,
			DefaultPersona: defaultPersona,
		},
		describerInfra,
	)
	memorySvc.SetRecallNotifier(recallCtrl.Notify)
	// 依赖顺序：记忆压缩排空需在关闭召回索引和 SQLite 之前执行。
	defer closeMemoryService(memorySvc)
	reloader := newAgentRuntimeReloader(
		*cfg,
		storageInfra,
		llmRegistry,
		agentProxy,
		summarizerProxy,
		memorySvc,
		recallCtrl,
		describerInfra,
		visionModelFingerprint(baseModelCfg),
	)
	controlSvc := control.NewControlService(cfg.Control, storageInfra)

	if cfg.Bot.Name == "" {
		cfg.Bot.Name = config.DefaultBotName
	}
	if cfg.Onebot.WsURL == "" {
		cfg.Onebot.WsURL = config.DefaultWsURL
	}

	connector, _, pluginScheduler, runtimeConfigName, err := resolveAndWireConnector(
		ctx,
		connectorRegistry,
		agentName,
		ConnectorDeps{
			Config:   *cfg,
			DataDir:  dataDir,
			Storage:  storageInfra,
			ImgCache: imgCache,
		},
		storageInfra,
		agentSvc,
		memorySvc,
		pluginSvc,
		controlSvc,
		event.SchedulerOptions{},
	)
	if err != nil {
		logger.Fatal("初始化平台连接器失败", logger.Err(err))
	}
	_, _ = loadPlatformConfigByName(ctx, storageInfra, cfg, runtimeConfigName)
	if cfg.Onebot.WsURL == "" {
		cfg.Onebot.WsURL = config.DefaultWsURL
	}
	defer func() {
		if err := connector.Close(); err != nil {
			logger.Warn("关闭平台连接器失败", logger.Err(err))
		}
	}()
	defer func() {
		if err := pluginScheduler.Close(); err != nil {
			logger.Warn("关闭插件定时调度器失败", logger.Err(err))
		}
	}()

	switch connector.Platform() {
	case entity.PlatformOneBot:
		logger.Info("PlumeBot 启动，正在连接 OneBot (NapCat)",
			logger.S("name", cfg.Bot.Name),
			logger.S("platform", connector.Platform()),
			logger.S("platform_config", runtimeConfigName),
			logger.S("ws_url", cfg.Onebot.WsURL),
			logger.S("llm_provider", entryProvider(chat)),
			logger.S("llm_model", chat.Model),
			logger.S("llm_base_url", entryBaseURL(chat)),
			logger.S("llm_api_key_set", strconv.FormatBool(chat.APIKey != "")),
			logger.S("vision_model", cfg.LLM.VisionModel),
		)
	case entity.PlatformQQBot:
		logger.Info("PlumeBot 启动，正在连接 QQ 官方机器人平台",
			logger.S("name", cfg.Bot.Name),
			logger.S("platform", connector.Platform()),
			logger.S("platform_config", runtimeConfigName),
			logger.B("qqbot_sandbox", cfg.QQBot.Sandbox),
			logger.S("llm_provider", entryProvider(chat)),
			logger.S("llm_model", chat.Model),
			logger.S("llm_base_url", entryBaseURL(chat)),
			logger.S("llm_api_key_set", strconv.FormatBool(chat.APIKey != "")),
			logger.S("vision_model", cfg.LLM.VisionModel),
		)
	default:
		logger.Info("PlumeBot 启动，正在运行平台连接器",
			logger.S("name", cfg.Bot.Name),
			logger.S("platform", connector.Platform()),
			logger.S("platform_config", runtimeConfigName),
			logger.S("llm_provider", entryProvider(chat)),
			logger.S("llm_model", chat.Model),
			logger.S("llm_base_url", entryBaseURL(chat)),
			logger.S("llm_api_key_set", strconv.FormatBool(chat.APIKey != "")),
			logger.S("vision_model", cfg.LLM.VisionModel),
		)
	}
	restartCh := make(chan struct{}, 1)
	updaterInfra, updaterErr := updater.New(updater.Config{
		Repo:            cfg.Update.Repo,
		ProxyURL:        cfg.Update.ProxyURL,
		Mirrors:         cfg.Update.Mirrors,
		AllowPrerelease: cfg.Update.AllowPrerelease,
		ConfigPath:      configPath,
		DataDir:         dataDir,
		WebDir:          cfg.Admin.WebDir,
	})
	if updaterErr != nil {
		logger.Warn("初始化自动更新器失败，在线更新不可用", logger.Err(updaterErr))
	}
	var exePath string
	if updaterInfra != nil {
		exePath = updaterInfra.ExecutablePath()
	} else {
		exePath, _ = os.Executable()
	}
	updateSvc := updatesvc.NewService(updatesvc.Options{
		Enabled:         cfg.Update.IsEnabled() && updaterErr == nil,
		AllowPrerelease: cfg.Update.AllowPrerelease,
		CurrentInfo:     version.Current(),
	}, updaterInfra, func() {
		select {
		case restartCh <- struct{}{}:
		default:
		}
	})
	logger.Info("在线更新模块已就绪",
		logger.S("version", updateSvc.VersionInfo().Version),
		logger.S("can_update", strconv.FormatBool(updateSvc.VersionInfo().CanUpdate)))

	var webSrv *http.Server
	if cfg.Admin.Enabled {
		metricsSvc := metricssvc.New(sysmetrics.NewCollector(dataDir, logger.Dir(), pluginsDir))
		metricsSvc.Start()
		defer metricsSvc.Close()
		dirSyncer, _ := connector.(domain.DirectorySyncer)
		webSrv = startAdminWeb(*cfg, rawSeedCfg, connector.Platform(), runtimeConfigName, dataDir, exePath, storageInfra, memorySvc, controlSvc, updateSvc, reloader, dirSyncer, toolsRegistry.Descriptors(ctx), web.WithMetricsService(metricsSvc))
	} else {
		webSrv = startPingWebOnHost(adminEffectiveHost(cfg.Admin.Host), cfg.Admin.Port)
	}

	// 启动连接器主循环与插件定时调度器。
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()
	runDone := make(chan error, 1)
	go func() {
		runDone <- connector.Run(runCtx)
	}()
	pluginScheduler.Start(ctx)

	// 等待退出信号、重启请求或连接器结束，然后按逆序释放资源。
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(quit)

	shouldRestart := false
	runAlreadyExited := false
	select {
	case sig := <-quit:
		logger.Info("收到退出信号，开始优雅关闭", logger.S("signal", sig.String()))
	case <-restartCh:
		shouldRestart = true
		logger.Info("收到服务重启信号，开始优雅关闭并重新拉起进程")
	case runErr := <-runDone:
		runAlreadyExited = true
		if runErr != nil {
			logger.Error("平台连接器异常退出，开始关闭", logger.S("platform", connector.Platform()), logger.Err(runErr))
		} else {
			logger.Info("平台连接器已退出，开始关闭", logger.S("platform", connector.Platform()))
		}
	}

	drainRuntime(webSrv, pluginScheduler, runCancel, runDone, runAlreadyExited, connector)
	logger.Info("服务正在关闭，开始释放资源")

	return shouldRestart, exePath
}

func pruneImageCacheOnStart(c *imagecache.Cache) {
	if c == nil {
		return
	}
	removed, err := c.Prune()
	if err != nil {
		logger.Warn("启动清理图片缓存出现异常", logger.I("removed", removed), logger.Err(err))
		return
	}
	if removed > 0 {
		logger.Info("启动清理过期或超限图片缓存完成", logger.I("removed", removed))
	}
}

func closeMemoryService(memSvc *memory.MemoryService) {
	if memSvc == nil {
		return
	}
	if err := memSvc.Close(); err != nil {
		logger.Warn("关闭记忆服务排空失败", logger.Err(err))
	}
}

const (
	webShutdownTimeout     = 5 * time.Second
	adminPortStartRetries  = 5
	adminPortRetryInterval = 300 * time.Millisecond
)

// startAdminWeb 构建并启动管理后端 web 服务。
func startAdminWeb(
	cfg config.Config,
	rawSeedCfg config.Config,
	runtimePlatform, runtimeConfigName, dataDir, exePath string,
	store domain.Storage,
	memSvc *memory.MemoryService,
	groupCfgInv domain.GroupConfigInvalidator,
	updateSvc domain.UpdateService,
	reloader domain.AgentRuntimeReloader,
	dirSyncer domain.DirectorySyncer,
	availableTools []entity.AvailableTool,
	routerOpts ...web.RouterOption,
) *http.Server {
	handler := buildAdminWebHandler(
		cfg, rawSeedCfg, runtimePlatform, runtimeConfigName, dataDir, exePath,
		store, memSvc, groupCfgInv, updateSvc, reloader, dirSyncer, availableTools, routerOpts...,
	)
	return newAdminWebServer(handler, adminEffectiveHost(cfg.Admin.Host), adminEffectivePort(cfg.Admin.Port))
}

// buildAdminWebHandler 装配管理后端服务依赖与 HTTP 路由处理器。
func buildAdminWebHandler(
	cfg config.Config,
	rawSeedCfg config.Config,
	runtimePlatform, runtimeConfigName, dataDir, exePath string,
	store domain.Storage,
	memSvc *memory.MemoryService,
	groupCfgInv domain.GroupConfigInvalidator,
	updateSvc domain.UpdateService,
	reloader domain.AgentRuntimeReloader,
	dirSyncer domain.DirectorySyncer,
	availableTools []entity.AvailableTool,
	routerOpts ...web.RouterOption,
) http.Handler {
	secret, err := resolveAdminJWTSecret(dataDir, cfg.Admin.JWTSecret)
	if err != nil {
		logger.Fatal("解析 admin JWT 密钥失败", logger.Err(err))
	}
	ttl := time.Duration(cfg.Admin.TokenTTLSeconds) * time.Second
	if ttl <= 0 {
		ttl = time.Duration(config.DefaultAdminTokenTTLSeconds) * time.Second
	}
	mgr := jwt.NewManager(secret, ttl)
	seedOneBot := entity.OneBotPlatformConfig{
		SelfID:      strings.TrimSpace(rawSeedCfg.Bot.SelfID),
		WsURL:       strings.TrimSpace(rawSeedCfg.Onebot.WsURL),
		AccessToken: strings.TrimSpace(rawSeedCfg.Onebot.AccessToken),
	}
	if seedOneBot.WsURL == "" {
		seedOneBot.WsURL = config.DefaultWsURL
	}
	seedQQBot := entity.QQBotPlatformConfig{
		AppID:        strings.TrimSpace(rawSeedCfg.QQBot.AppID),
		ClientSecret: strings.TrimSpace(rawSeedCfg.QQBot.ClientSecret),
		Sandbox:      rawSeedCfg.QQBot.Sandbox,
	}
	adminSvc := admin.NewService(
		store,
		memSvc,
		mgr,
		admin.WithPlatformDefaults(seedOneBot, seedQQBot, runtimePlatform),
		admin.WithRuntimePlatformConfig(runtimeConfigName),
		admin.WithQRProviders(qqbot.NewQRConnectProvider()),
		admin.WithGroupConfigInvalidator(groupCfgInv),
		admin.WithRuntimeReloader(reloader),
		admin.WithDirectorySyncer(dirSyncer),
		admin.WithAvailableTools(availableTools),
	)
	logDir := logger.Dir()
	logSvc := logsvc.New(logfile.New(logDir))
	logger.Info("日志浏览已启用", logger.S("logs_dir", logDir))
	webDir, webFound := resolveAdminWebDir(cfg.Admin.WebDir, exePath)
	if webFound {
		logger.Info("前端静态资源目录已就绪", logger.S("web_dir", webDir))
	} else {
		logger.Warn("未找到前端入口 index.html，管理页面暂不可访问", logger.S("web_dir", webDir))
	}
	return web.NewRouter(adminSvc, logSvc, updateSvc, mgr, webDir, routerOpts...)
}

func adminEffectiveHost(host string) string {
	if trimmed := strings.TrimSpace(host); trimmed != "" {
		return trimmed
	}
	return config.DefaultAdminHost
}

func adminEffectivePort(port int) int {
	if port <= 0 {
		return config.DefaultAdminPort
	}
	return port
}

// startPingWeb 启动仅暴露 /ping 的存活探针服务（默认回环监听）。
func startPingWeb(port int) *http.Server {
	return startPingWebOnHost(config.DefaultAdminHost, port)
}

// startPingWebOnHost 在指定 host 上启动仅暴露 /ping 的存活探针服务。
func startPingWebOnHost(host string, port int) *http.Server {
	effectiveHost := adminEffectiveHost(host)
	effectivePort := adminEffectivePort(port)
	l, addr := listenAdminPortOnHost(effectiveHost, effectivePort, config.MaxAdminPort, adminPortStartRetries, adminPortRetryInterval)
	if l == nil {
		logger.Warn("web 探针服务未启动：端口范围被占用",
			logger.I("start_port", effectivePort), logger.I("max_port", config.MaxAdminPort))
		return nil
	}
	srv := newWebServer(addr)
	go func() {
		if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("web 服务异常退出", logger.Err(err))
		}
	}()
	logger.Info("web 服务启动", logger.S("addr", addr))
	return srv
}

// resolveAdminWebDir 按配置、可执行文件目录、dist 目录与工作目录依次探测前端静态产物。
func resolveAdminWebDir(configured, exePath string) (string, bool) {
	return resolveAdminWebDirFrom(configured, exePath, ".")
}

func resolveAdminWebDirFrom(configured, exePath, workDir string) (string, bool) {
	if trimmed := strings.TrimSpace(configured); trimmed != "" {
		return trimmed, isReadyWebDir(trimmed)
	}
	var exeWeb string
	var candidates []string
	if strings.TrimSpace(exePath) != "" {
		exeWeb = filepath.Join(filepath.Dir(exePath), config.DefaultAdminWebDir)
		candidates = append(candidates, exeWeb)
	}
	distDir := filepath.Join(workDir, "web", "dist")
	workWeb := filepath.Join(workDir, config.DefaultAdminWebDir)
	candidates = append(candidates, distDir, workWeb)
	for _, cand := range candidates {
		if isReadyWebDir(cand) {
			return cand, true
		}
	}
	if exeWeb != "" && !isViteSourceDir(exeWeb) {
		return exeWeb, false
	}
	return distDir, false
}

func isReadyWebDir(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "index.html"))
	if err != nil || info.IsDir() || info.Size() == 0 {
		return false
	}
	return !isViteSourceDir(dir)
}

// isViteSourceDir 排除未构建的 Vite 开发源码目录，避免误将其当作静态产物。
func isViteSourceDir(dir string) bool {
	for _, cfgName := range []string{"vite.config.js", "vite.config.ts"} {
		if info, err := os.Stat(filepath.Join(dir, cfgName)); err == nil && !info.IsDir() {
			return true
		}
	}
	if pkgInfo, err := os.Stat(filepath.Join(dir, "package.json")); err == nil && !pkgInfo.IsDir() {
		if mainInfo, err := os.Stat(filepath.Join(dir, "src", "main.js")); err == nil && !mainInfo.IsDir() {
			return true
		}
	}
	idxPath := filepath.Join(dir, "index.html")
	if info, err := os.Stat(idxPath); err == nil && !info.IsDir() && info.Size() <= 64*1024 {
		if raw, err := os.ReadFile(idxPath); err == nil && strings.Contains(string(raw), "/src/main.js") {
			return true
		}
	}
	return false
}

// resolveAdminJWTSecret 解析管理端 JWT 密钥，未配置时生成并持久化到数据目录。
func resolveAdminJWTSecret(dataDir, configured string) (string, error) {
	if configured != "" {
		logger.Info("admin JWT 密钥来自配置（jwt_secret）")
		return configured, nil
	}
	path := filepath.Join(dataDir, "admin_jwt_secret")
	if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
		logger.Info("admin JWT 密钥复用已持久化文件", logger.S("path", path))
		return strings.TrimSpace(string(b)), nil
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	secret := base64.RawURLEncoding.EncodeToString(b)
	if err := os.WriteFile(path, []byte(secret), 0o600); err != nil {
		return "", err
	}
	logger.Info("admin JWT 密钥已生成并持久化（0600）", logger.S("path", path))
	return secret, nil
}

// newAdminWebServer 扫描可用端口并启动管理后端 HTTP 服务。
func newAdminWebServer(handler http.Handler, host string, startPort int) *http.Server {
	l, addr := listenAdminPortOnHost(adminEffectiveHost(host), startPort, config.MaxAdminPort, adminPortStartRetries, adminPortRetryInterval)
	if l == nil {
		logger.Warn("admin web 未启动：端口范围被占用",
			logger.S("host", adminEffectiveHost(host)),
			logger.I("start_port", startPort), logger.I("max_port", config.MaxAdminPort))
		return nil
	}
	srv := &http.Server{Addr: addr, Handler: handler}
	go func() {
		if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("admin web 服务异常退出", logger.Err(err))
		}
	}()
	logger.Info("admin web 服务启动", logger.S("addr", addr))
	return srv
}

// listenAdminPort 先短重试起始端口等待旧进程释放，仍占用则向后顺延扫描（默认回环监听）。
func listenAdminPort(startPort, maxPort, startRetries int, retryInterval time.Duration) (net.Listener, string) {
	return listenAdminPortOnHost(config.DefaultAdminHost, startPort, maxPort, startRetries, retryInterval)
}

// listenAdminPortOnHost 在指定 host 上监听管理端口，起始端口短暂占用则等待，仍占用则向后顺延扫描。
func listenAdminPortOnHost(host string, startPort, maxPort, startRetries int, retryInterval time.Duration) (net.Listener, string) {
	if startPort > maxPort {
		return nil, ""
	}
	effectiveHost := adminEffectiveHost(host)
	startAddr := net.JoinHostPort(effectiveHost, strconv.Itoa(startPort))
	for attempt := 0; attempt <= startRetries; attempt++ {
		l, err := net.Listen("tcp", startAddr)
		if err == nil {
			return l, startAddr
		}
		if attempt < startRetries {
			time.Sleep(retryInterval)
			continue
		}
		logger.Warn("admin web 起始端口被占用，尝试顺延端口", logger.S("addr", startAddr), logger.Err(err))
	}

	for port := startPort + 1; port <= maxPort; port++ {
		addr := net.JoinHostPort(effectiveHost, strconv.Itoa(port))
		l, err := net.Listen("tcp", addr)
		if err == nil {
			return l, addr
		}
		logger.Warn("admin web 端口被占用，尝试下一个", logger.S("addr", addr), logger.Err(err))
	}
	return nil, ""
}

// newWebServer 构建仅含健康检查 /ping 的 HTTP 服务。
func newWebServer(addr string) *http.Server {
	r := gin.New()
	r.Use(web.Recovery())
	r.Use(web.AccessLogger())
	r.GET("/ping", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"message": "pong"})
	})
	return &http.Server{Addr: addr, Handler: r}
}

func entryProvider(e config.LLMModelConfig) string {
	if e.Provider == "" {
		return config.DefaultLLMProvider
	}
	return e.Provider
}

func entryBaseURL(e config.LLMModelConfig) string {
	if e.BaseURL == "" {
		return config.DefaultOpenAIBaseURL
	}
	return e.BaseURL
}
