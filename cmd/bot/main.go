// PlumeBot 唯一入口。第二阶段：接入 ZeroBot 连接 NapCat，接收事件并分发。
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
	"plumebot/internal/infra/sqlite"
	"plumebot/internal/infra/updater"
	"plumebot/internal/service/admin"
	"plumebot/internal/service/agent"
	"plumebot/internal/service/control"
	"plumebot/internal/service/event"
	logsvc "plumebot/internal/service/log"
	"plumebot/internal/service/memory"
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

	// 初始化日志（先以默认 info 级别）：使配置加载阶段（模板写入、env 覆盖）的日志可见，
	// 且配置加载失败时 Fatal 能落盘/打终端。读到 log.level 后再经 SetLevel 应用（下方）。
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

// run 执行主程序完整生命周期；通过返回值指示退出后是否需要拉起新版可执行文件，
// 保证全部 defer 资源（记忆压缩排空、插件子进程、召回索引、SQLite WAL）在重启前按 LIFO 顺序彻底释放。
func run() (bool, string) {

	// 1. 加载并校验配置（数据根目录同时用于检查更新待补全标记）
	dataDir := "data"
	cfg, err := config.LoadWithUpdateCheck("config.yaml", dataDir)
	if err != nil {
		logger.Fatal("加载配置失败", logger.Err(err))
	}
	if err := config.Validate(cfg); err != nil {
		logger.Fatal("配置校验失败", logger.Err(err))
	}
	logger.SetLevel(cfg.Log.Level)
	updater.CleanupWebResiduals(cfg.Admin.WebDir)

	// 2. 创建 infra 实现
	ctx := context.Background()
	// LLM 注册中心：本期仅注册 openai（OpenAI 兼容接口）provider；
	// 工具注册表：P3-004 起注册记忆更新工具（store_fact/learn_jargon/forget_fact），
	// 经 cfg.Tools.Enabled 决定是否注入 Agent。
	toolsRegistry := ai.NewToolsRegistry()
	llmRegistry := ai.NewRegistry()
	if err := llmRegistry.Register(config.DefaultLLMProvider, ai.NewOpenAIFactory(toolsRegistry)); err != nil {
		logger.Fatal("注册 LLM provider 失败", logger.Err(err))
	}
	// 数据根目录：SQLite 库 + base64:// 图片缓存（data/image_cache/）共用。
	storageInfra, err := sqlite.Open(dataDir)
	if err != nil {
		logger.Fatal("打开 SQLite 失败", logger.Err(err))
	}
	defer storageInfra.Close()

	// P9-005 平台连接配置入库：使用未叠加环境变量的原始 YAML 无感 Seed，
	// 再以 DB 为基础配置并叠加环境变量（环境变量值绝不写回数据库）。
	rawSeedCfg := cfg.RawWithoutEnv()
	if err := seedAndLoadPlatformConfigs(ctx, storageInfra, cfg); err != nil {
		logger.Fatal("初始化平台连接配置失败", logger.Err(err))
	}
	// P10-001 LLM 模型池与多 Agent 配置入库：首启从原始 YAML 无感 Seed，再以 DB 活跃 Agent + 模型池装配运行态。
	activeAgent, baseModelCfg, err := seedAndLoadLLMAndAgent(ctx, storageInfra, cfg)
	if err != nil {
		logger.Fatal("初始化 LLM 与 Agent 配置失败", logger.Err(err))
	}
	// base64:// 入链图片缓存：内容级去重落盘，URL 存路径闭合（base64 不入库原则）。
	imgCache := imagecache.New(dataDir)
	pruneImageCacheOnStart(imgCache)

	// P3-004 记忆更新工具：Agent 对话中经 tool calling 写 SQLite（事实/黑话）。
	// 会话身份（群/用户）由 P6-002 消息管线经 ctx 注入，工具经 entity.SessionFrom 读取。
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

	// 记忆召回始终注册，但仅在 recall_memory 已启用时启动后台索引器。
	// embedding_model 留空时索引/查询仍可用 FTS 关键词，不发起外部向量请求。
	recallCtrl := newRecallRuntimeController(ctx, storageInfra, storageInfra, *cfg)
	if err := toolsRegistry.Register("recall_memory", tools.NewRecallTool(recallCtrl.Recaller()).Tool()); err != nil {
		logger.Fatal("注册 recall_memory 失败", logger.Err(err))
	}
	defer func() {
		if err := recallCtrl.Close(); err != nil {
			logger.Warn("关闭记忆召回索引器失败", logger.Err(err))
		}
	}()
	// B-015 群管理动作工具：能力经 ctx 注入的 GroupManager 执行（per-event），
	// 工具自身无依赖；护栏（per-group 开关 + 管理员校验）在 onebot 实现内集中把关，
	// per-group 开关 group_config.group_mgmt_enabled 默认 1 开（0 = 显式关闭）。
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

	// P4-001 人格模板 + P6-001 运行时生效：
	// persona 模板按当前活跃 Agent 名由 service/memory BuildMessages 每次组装现查注入 system 消息
	//（改 persona 表即时生效，无需重启）。此处仅启动兜底检查（无模板则固化当前生效人设）
	// 与计算 defaultPersona（组装兜底）；cfg.Agent.SystemPrompt 置空使 Instruction 为空，
	// 人格不再经 infra 注入（见 provider 工厂注释）。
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
	// P6-001 审查 BUG-4：persona 表是人格唯一生效来源，config.agent.system_prompt 仅作兜底。
	// 启动时提示，避免用户改 config 后困惑「改了不生效」。
	if personaFound {
		logger.Info("人格来自 DB persona 表，由组装现查（改 persona 表即时生效；config.agent.system_prompt 仅作兜底）",
			logger.S("agent", agentName))
	} else {
		logger.Info("已 seed 默认人格模板，由组装现查（改 persona 表即时生效）", logger.S("agent", agentName))
	}

	// P6-001：defaultPersona 作为组装兜底传给 NewMemoryService；Instruction 置空（人格走组装）。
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
	chat, _ := cfg.LLM.ChatEntry() // 已由 NewAgent 校验过非空；兜底空条目避免日志 panic
	logger.Info("对话 Agent 已构建", logger.S("agent", agentName), logger.S("model", chat.Model))
	// 窗口压缩摘要器：与对话 Agent 分离（无人设、无工具，单次模型调用；使用未叠加 Agent 覆盖的基础模型配置）。
	summarizerInfra, err := ai.NewSummarizer(ctx, baseModelCfg)
	if err != nil {
		logger.Fatal("初始化摘要器失败", logger.Err(err))
	}
	logger.Info("摘要器已构建", logger.S("model", chat.Model))
	// 阶段2 图片描述器：vision_model 配置时启用，P6-001 组装经 BuildMessages 惰性调用；
	// vision_model 为空 → 描述关闭（nil），图片只落 [图片] 占位。
	var describerInfra domain.MediaDescriber
	if vision, ok := baseModelCfg.LLM.VisionEntry(); ok {
		describerInfra, err = ai.NewMediaDescriber(ctx, baseModelCfg)
		if err != nil {
			logger.Fatal("初始化图片描述器失败", logger.Err(err))
		}
		logger.Info("图片描述器已构建", logger.S("model", vision.Model))
	} else if baseModelCfg.LLM.VisionModel != "" {
		// P6-001 审查 BUG-5：vision_model 填了但未指向任何 models 条目 → 描述静默关闭，显式告警。
		logger.Warn("llm.vision_model 已配置但未指向任何 models 条目，图片描述关闭（检查 models 列表的 name）",
			logger.S("vision_model", baseModelCfg.LLM.VisionModel))
	}
	// P4-002 插件系统：go-plugin 子进程（stdio）。service/plugin 经注入的工厂拉起插件进程，
	// 避免 service 直接依赖 SDK；接线来自 plugin-sdk（方案 A：宿主与插件共用独立 SDK module）。
	// 协议见架构 §8.6：宿主只校验指令集，不执行动作（回复发送见 P6-002）。
	pluginSvc := plugin.NewPluginService(func(exePath string) (plugin.PluginClient, error) {
		return sdkplugin.NewClient(exePath)
	})
	if err := pluginSvc.Discover("./plugins"); err != nil {
		logger.Warn("插件发现失败", logger.Err(err))
	}
	defer pluginSvc.Close()

	// 3. 注入 service 与两阶段装配平台连接器（Agent/Summarizer 使用原子热替换代理支持 P10-002 同平台热重载）
	agentProxy := newSwappableAgent(agentInfra)
	summarizerProxy := newSwappableSummarizer(summarizerInfra)
	connectorRegistry, err := newDefaultConnectorRegistry()
	if err != nil {
		logger.Fatal("初始化连接器注册表失败", logger.Err(err))
	}

	agentSvc := agent.NewAgentService(agentProxy)
	// P6-001：组装器注入（builder 携带组装预算 llm.prompt + persona 查询键 + 兜底人设）。
	memorySvc := memory.NewMemoryService(
		memory.NewWindow(), storageInfra, summarizerProxy,
		memory.BuilderConfig{
			Prompt:         cfg.LLM.Prompt,
			AgentName:      agentName,
			DefaultPersona: defaultPersona,
		},
		describerInfra,
	)
	// P6-003-3 停机排空：紧随 NewMemoryService 注册 defer（位于 storageInfra.Close 与 recallCtrl.Close 之后），
	// 确保在 drainRuntime 停止连接器与调度器后、关闭召回索引和 SQLite 之前排空在途压缩并刷盘未归档摘要。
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
	// P5-001 触发控制：注入全局 cfg.Control.Mode（空 → mention 兜底）与存储（读 per-group group_config）。
	controlSvc := control.NewControlService(cfg.Control, storageInfra)

	if cfg.Bot.Name == "" {
		cfg.Bot.Name = config.DefaultBotName // 展示用兜底
	}
	if cfg.Onebot.WsURL == "" {
		cfg.Onebot.WsURL = config.DefaultWsURL // 与 onebot 内部兜底保持一致，保证日志显示真实连接地址
	}

	// 4. 先只读解析目标平台并完成连接器第一阶段构造与两阶段挂载，成功后再单事务落库激活并清理跨平台遗留定时计划，
	//    确保连接器未注册或构造失败时不误删存量定时计划、不将失败平台锁死在数据库中。
	connector, _, pluginScheduler, err := resolveAndWireConnector(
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
			logger.S("ws_url", cfg.Onebot.WsURL),
			logger.S("llm_provider", entryProvider(chat)),
			logger.S("llm_model", chat.Model),
			logger.S("llm_base_url", entryBaseURL(chat)),
			logger.S("llm_api_key_set", strconv.FormatBool(chat.APIKey != "")), // 只标记是否配置，绝不打印密钥本身
			logger.S("vision_model", cfg.LLM.VisionModel),
		)
	case entity.PlatformQQBot:
		logger.Info("PlumeBot 启动，正在连接 QQ 官方机器人平台",
			logger.S("name", cfg.Bot.Name),
			logger.S("platform", connector.Platform()),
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
			logger.S("llm_provider", entryProvider(chat)),
			logger.S("llm_model", chat.Model),
			logger.S("llm_base_url", entryBaseURL(chat)),
			logger.S("llm_api_key_set", strconv.FormatBool(chat.APIKey != "")),
			logger.S("vision_model", cfg.LLM.VisionModel),
		)
	}
	// 5.1 在线更新服务（P8-003；P8-004 将注入管理后端路由）：
	restartCh := make(chan struct{}, 1)
	updaterInfra, updaterErr := updater.New(updater.Config{
		Repo:       cfg.Update.Repo,
		ProxyURL:   cfg.Update.ProxyURL,
		Mirrors:    cfg.Update.Mirrors,
		ConfigPath: "config.yaml",
		DataDir:    dataDir,
		WebDir:     cfg.Admin.WebDir,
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

	// 5.2 web 服务（P7-001 升级为配置管理控制台）：
	//   - admin.enabled=true：jwt secret 解析 → admin service → handler/web.NewRouter（/ping + /api/v1 + 前端页）
	//     → 端口扫描监听（admin.port 起，被占用逐次 +1，扫描至 MaxAdminPort；全失败仅告警返回 nil）；
	//   - false：回退仅健康检查 /ping（startPingWeb，回环绑定 127.0.0.1:<admin.port>，端口占用短重试/顺延）。
	// ListenAndServe/Serve 放 goroutine，运行错误（非主动关闭）仅告警——web 是辅助服务，不拖垮 bot 核心。
	var web *http.Server
	if cfg.Admin.Enabled {
		web = startAdminWeb(*cfg, rawSeedCfg, connector.Platform(), dataDir, exePath, storageInfra, memorySvc, controlSvc, updateSvc, reloader, toolsRegistry.Descriptors(ctx))
	} else {
		web = startPingWeb(cfg.Admin.Port)
	}

	// 5.3 启动平台连接器（独立 goroutine + runDone 通道汇合）与插件定时调度器。
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()
	runDone := make(chan error, 1)
	go func() {
		runDone <- connector.Run(runCtx)
	}()
	pluginScheduler.Start(ctx)

	// 5.4 阻塞等待退出信号（Ctrl+C / SIGTERM）、自更新重启信号或连接器不可恢复退出，
	// 收到后按严格逆序收敛（web.Shutdown → pluginScheduler.Close → cancel(runCtx)+<-runDone → connector.Close），
	// 再由 return run() 触发既有 defer 链（closeMemoryService → pluginSvc.Close → recallCtrl.Close → storageInfra.Close → logger.Sync）。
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

	drainRuntime(web, pluginScheduler, runCancel, runDone, runAlreadyExited, connector)
	logger.Info("运行态入口与连接器已关闭，清理剩余资源（记忆压缩排空 → 插件 → 召回索引 → 存储 → 日志）")

	return shouldRestart, exePath
}

// pruneImageCacheOnStart 在启动阶段按年龄与容量阈值清理历史图片缓存，异常仅告警不阻断启动（B-022 / P6-003-3）。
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

// closeMemoryService 在停机阶段排空在途异步压缩协程并将未归档摘要安全刷盘（P6-003-3）。
func closeMemoryService(memSvc *memory.MemoryService) {
	if memSvc == nil {
		return
	}
	if err := memSvc.Close(); err != nil {
		logger.Warn("关闭记忆服务排空失败", logger.Err(err))
	}
}

// webShutdownTimeout 是 web 服务优雅关闭的等待上限（通常瞬时完成）。
// adminPortStartRetries / adminPortRetryInterval 用于自更新重启瞬间等待旧进程释放起始端口，防止端口漂移。
const (
	webShutdownTimeout     = 5 * time.Second
	adminPortStartRetries  = 5
	adminPortRetryInterval = 300 * time.Millisecond
)

// startAdminWeb 构建并启动管理后端 web 服务（P7-001）：
// JWT secret 解析 → admin service → 日志查询 service（infra/logfile 读 zap JSON 日志文件，
// 架构 §17.6）→ handler/web.NewRouter → 端口扫描监听。
// 返回的 *http.Server 供优雅关闭；全端口占用时返回 nil（打破 shutdown 判空）。
func startAdminWeb(
	cfg config.Config,
	rawSeedCfg config.Config,
	runtimePlatform, dataDir, exePath string,
	store domain.Storage,
	memSvc *memory.MemoryService,
	groupCfgInv domain.GroupConfigInvalidator,
	updateSvc domain.UpdateService,
	reloader domain.AgentRuntimeReloader,
	availableTools []entity.AvailableTool,
) *http.Server {
	handler := buildAdminWebHandler(
		cfg, rawSeedCfg, runtimePlatform, dataDir, exePath,
		store, memSvc, groupCfgInv, updateSvc, reloader, availableTools,
	)
	return newAdminWebServer(handler, adminEffectivePort(cfg.Admin.Port))
}

// buildAdminWebHandler 装配管理后端完整服务依赖与 HTTP 路由处理器（供启动与测试复用，不绑定端口）。
func buildAdminWebHandler(
	cfg config.Config,
	rawSeedCfg config.Config,
	runtimePlatform, dataDir, exePath string,
	store domain.Storage,
	memSvc *memory.MemoryService,
	groupCfgInv domain.GroupConfigInvalidator,
	updateSvc domain.UpdateService,
	reloader domain.AgentRuntimeReloader,
	availableTools []entity.AvailableTool,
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
		admin.WithGroupConfigInvalidator(groupCfgInv),
		admin.WithRuntimeReloader(reloader),
		admin.WithAvailableTools(availableTools),
	)
	// 日志浏览依赖：读取 pkg/logger 实际生效目录（~/.plumebot/logs）下的 JSON 日志文件。
	logDir := logger.Dir()
	logSvc := logsvc.New(logfile.New(logDir))
	logger.Info("日志浏览已启用", logger.S("logs_dir", logDir))
	webDir, webFound := resolveAdminWebDir(cfg.Admin.WebDir, exePath)
	if webFound {
		logger.Info("前端静态资源目录已就绪", logger.S("web_dir", webDir))
	} else {
		logger.Warn("未找到前端入口 index.html，管理页面暂不可访问（放置前端文件后刷新即生效，API 不受影响）", logger.S("web_dir", webDir))
	}
	return web.NewRouter(adminSvc, logSvc, updateSvc, mgr, webDir)
}

// adminEffectivePort 返回管理/探针 web 服务生效起始端口（≤0 回退 DefaultAdminPort）。
func adminEffectivePort(port int) int {
	if port <= 0 {
		return config.DefaultAdminPort
	}
	return port
}

// startPingWeb 启动仅暴露 /ping 的存活探针服务（admin.enabled=false 时回退），回环绑定并支持起始端口短重试与顺延。
func startPingWeb(port int) *http.Server {
	effectivePort := adminEffectivePort(port)
	l, addr := listenAdminPort(effectivePort, config.MaxAdminPort, adminPortStartRetries, adminPortRetryInterval)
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

// resolveAdminWebDir 解析管理前端静态资源目录，按优先级探测：
//  1. 显式配置的 admin.web_dir（非空时直接使用，不再回退）；
//  2. <可执行文件目录>/web（生产发布/自更新默认目录）；
//  3. ./web/dist（本地源码构建默认输出目录）；
//  4. ./web（工作目录兜底）。
//
// 未构建的 Vite 源码目录（含 vite.config.*、package.json+src/main.js 或 /src/main.js 入口）会被排除，
// 避免在仓库根目录编译或 go run 时误把开发态源码当成构建产物。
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

// resolveAdminJWTSecret 解析管理后端 JWT 密钥：
// 显式配置非空直接使用；否则读 data/admin_jwt_secret（存在即用，跨重启 token 保持有效），
// 不存在则生成 32 字节随机密钥写回（0600）。密钥绝不打印。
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
	// 只记生命周期与路径，密钥本身绝不入日志（架构 §17.5）。
	logger.Info("admin JWT 密钥已生成并持久化（0600）", logger.S("path", path))
	return secret, nil
}

// newAdminWebServer 在 startPort~MaxAdminPort 内寻找可用端口并启动 gin 服务（回环绑定）。
// 起始端口遇占用先短重试（兼容自更新重启瞬间端口释放延迟），仍占用再逐次 +1；
// 全范围失败仅告警并返回 nil（bot 核心继续运行，沿「web 辅助不拖垮」语义）。
func newAdminWebServer(handler http.Handler, startPort int) *http.Server {
	l, addr := listenAdminPort(startPort, config.MaxAdminPort, adminPortStartRetries, adminPortRetryInterval)
	if l == nil {
		logger.Warn("admin web 未启动：端口范围被占用",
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

// listenAdminPort 监听管理后端端口：先对 startPort 执行短重试等待旧实例释放套接字，
// 仍被占用再依次探测 startPort+1 .. maxPort。
func listenAdminPort(startPort, maxPort, startRetries int, retryInterval time.Duration) (net.Listener, string) {
	if startPort > maxPort {
		return nil, ""
	}
	startAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(startPort))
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
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		l, err := net.Listen("tcp", addr)
		if err == nil {
			return l, addr
		}
		logger.Warn("admin web 端口被占用，尝试下一个", logger.S("addr", addr), logger.Err(err))
	}
	return nil, ""
}

// newWebServer 构建仅含健康检查 /ping 的 gin web 服务。
// gin.New + 自定义中间件（web 包提供）：访问日志经 logger.GinAccessWriter 落 logs/gin.log、
// panic 经 zap 记 error.log——**不写 stdout/stderr**，健康轮询不再刷终端（架构 §17.1，
// 修正此前「注释称避免刷屏却仍 gin.Logger 打 stdout」的矛盾）。
// 仅作进程存活探针，不暴露任何管理/业务端点。
func newWebServer(addr string) *http.Server {
	r := gin.New()
	r.Use(web.Recovery())
	r.Use(web.AccessLogger())
	r.GET("/ping", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"message": "pong"})
	})
	return &http.Server{Addr: addr, Handler: r}
}

// entryProvider 返回条目实际生效的 provider 名（与 Registry.NewAgent 的兜底一致）。
func entryProvider(e config.LLMModelConfig) string {
	if e.Provider == "" {
		return config.DefaultLLMProvider
	}
	return e.Provider
}

// entryBaseURL 返回条目实际生效的 base_url（与 openai 工厂的兜底一致，保证日志显示真实端点）。
func entryBaseURL(e config.LLMModelConfig) string {
	if e.BaseURL == "" {
		return config.DefaultOpenAIBaseURL
	}
	return e.BaseURL
}
