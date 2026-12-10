package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler"
	"plumebot/internal/infra/sqlite"
	"plumebot/internal/service/agent"
	"plumebot/internal/service/control"
	"plumebot/internal/service/event"
	"plumebot/internal/service/memory"
	"plumebot/internal/service/plugin"
	"plumebot/pkg/config"
)

type fakeManagedConnector struct {
	platform string
	selfID   string

	mu            sync.Mutex
	steps         *[]string
	boundMsg      *handler.MessageHandler
	boundNotice   *handler.NoticeHandler
	workerStarted chan struct{}
	workerDelay   time.Duration
	closed        bool
}

func (f *fakeManagedConnector) record(step string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.steps != nil {
		*f.steps = append(*f.steps, step)
	}
}

func (f *fakeManagedConnector) Platform() string { return f.platform }

func (f *fakeManagedConnector) SelfID() string {
	f.record("self_id")
	return f.selfID
}

func (f *fakeManagedConnector) BindHandlers(msg *handler.MessageHandler, notice *handler.NoticeHandler) {
	f.mu.Lock()
	f.boundMsg = msg
	f.boundNotice = notice
	if f.steps != nil {
		*f.steps = append(*f.steps, "bind_handlers")
	}
	f.mu.Unlock()
}

func (f *fakeManagedConnector) SessionContext(ctx context.Context, _ entity.Session) context.Context {
	return ctx
}

func (f *fakeManagedConnector) Run(ctx context.Context) error {
	f.record("run_start")
	if f.workerStarted != nil {
		close(f.workerStarted)
	}
	<-ctx.Done()
	if f.workerDelay > 0 {
		time.Sleep(f.workerDelay)
	}
	f.record("run_worker_drained")
	return nil
}

func (f *fakeManagedConnector) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	if f.steps != nil {
		*f.steps = append(*f.steps, "connector_close")
	}
	return nil
}

type fakeAgent struct {
	reply string
}

func (a fakeAgent) Generate(_ context.Context, _ []entity.ChatMessage) (string, error) {
	return a.reply, nil
}

type fakeSummarizer struct{}

func (fakeSummarizer) Summarize(_ context.Context, _, _ string) (string, error) {
	return "", nil
}

type captureSender struct {
	sent []entity.Reply
}

func (s *captureSender) Send(_ context.Context, r entity.Reply) error {
	s.sent = append(s.sent, r)
	return nil
}

func TestConnectorRegistryAndTwoPhaseWiring(t *testing.T) {
	ctx := context.Background()

	reg := NewConnectorRegistry()
	if err := reg.Register("  ", func(context.Context, ConnectorDeps) (ManagedConnector, error) { return nil, nil }); err == nil {
		t.Fatal("空平台名注册应报错")
	}
	if err := reg.Register("onebot", nil); err == nil {
		t.Fatal("nil 工厂注册应报错")
	}

	var order []string
	fakeConn := &fakeManagedConnector{
		platform: entity.PlatformQQBot,
		selfID:   "80000000001",
		steps:    &order,
	}
	if err := reg.Register(entity.PlatformQQBot, func(_ context.Context, _ ConnectorDeps) (ManagedConnector, error) {
		order = append(order, "build")
		return fakeConn, nil
	}); err != nil {
		t.Fatalf("注册 qqbot 测试工厂失败: %v", err)
	}
	if err := reg.Register(entity.PlatformQQBot, func(_ context.Context, _ ConnectorDeps) (ManagedConnector, error) {
		return fakeConn, nil
	}); err == nil {
		t.Fatal("重复注册同一平台应报错")
	}
	if _, err := reg.Build(ctx, "unregistered", ConnectorDeps{}); err == nil {
		t.Fatal("未注册平台 Build 应返回错误")
	}

	// 验证默认注册表已注册 onebot 与 qqbot 且均可正常构建。
	defReg, err := newDefaultConnectorRegistry()
	if err != nil {
		t.Fatalf("构建默认连接器注册表失败: %v", err)
	}
	obConn, err := defReg.Build(ctx, entity.PlatformOneBot, ConnectorDeps{
		Config: config.Config{Bot: config.BotConfig{SelfID: "123456"}},
	})
	if err != nil {
		t.Fatalf("默认注册表构建 onebot 失败: %v", err)
	}
	defer obConn.Close()
	if obConn.Platform() != entity.PlatformOneBot || obConn.SelfID() != "123456" {
		t.Fatalf("onebot 连接器元数据不符: platform=%q selfID=%q", obConn.Platform(), obConn.SelfID())
	}
	qbConn, err := defReg.Build(ctx, entity.PlatformQQBot, ConnectorDeps{
		Config: config.Config{QQBot: config.QQBotConfig{AppID: "10203040", ClientSecret: "sec-test"}},
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("默认注册表构建 qqbot 失败: %v", err)
	}
	defer qbConn.Close()
	if qbConn.Platform() != entity.PlatformQQBot || qbConn.SelfID() != "80000000001" {
		t.Fatalf("qqbot 连接器元数据不符: platform=%q selfID=%q", qbConn.Platform(), qbConn.SelfID())
	}

	// 验证两阶段无环装配：Build → SelfID（注入 EventService）→ BindHandlers，且 bot 回复使用该 SelfID 落库。
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	defer store.Close()

	agentSvc := agent.NewAgentService(fakeAgent{reply: "[80000000001(PlumeBot)]: 你好世界"})
	memSvc := memory.NewMemoryService(
		memory.NewWindow(),
		store,
		fakeSummarizer{},
		memory.BuilderConfig{AgentName: "PlumeBot", DefaultPersona: "测试人设"},
		nil,
	)
	ctrlSvc := control.NewControlService(config.ControlConfig{Mode: "mention"}, store)
	pluginSvc := plugin.NewPluginService(nil)

	conn, _, sched, err := wireEventAndConnector(
		ctx,
		reg,
		entity.PlatformQQBot,
		ConnectorDeps{
			Config:  config.Config{Bot: config.BotConfig{Name: "PlumeBot"}},
			Storage: store,
		},
		store,
		agentSvc,
		memSvc,
		pluginSvc,
		ctrlSvc,
		event.SchedulerOptions{},
	)
	if err != nil {
		t.Fatalf("wireEventAndConnector 失败: %v", err)
	}
	defer conn.Close()
	defer sched.Close()

	wantOrder := "build,self_id,bind_handlers"
	if got := strings.Join(order, ","); got != wantOrder {
		t.Fatalf("两阶段装配顺序 = %q，期望 %q", got, wantOrder)
	}
	if fakeConn.boundMsg == nil || fakeConn.boundNotice == nil {
		t.Fatal("BindHandlers 应收到非 nil 的 MessageHandler 与 NoticeHandler")
	}

	// 驱动一条真实入站消息穿过刚绑定的 MessageHandler，验证 EventService 已获得 SelfID("80000000001")：
	// 既能剥除 "[80000000001(PlumeBot)]: " 前缀，又以 UserID="80000000001" 追加窗口回复。
	sender := &captureSender{}
	msgCtx := domain.WithSender(ctx, sender)
	inMsg := entity.Message{
		MessageID:   "m-1",
		MessageType: "group",
		GroupID:     "80000000010",
		UserID:      "80000000011",
		SenderName:  "小明",
		Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "在吗"}},
		Mentioned:   true,
		Timestamp:   1700000000,
	}
	if err := fakeConn.boundMsg.Handle(msgCtx, inMsg); err != nil {
		t.Fatalf("处理测试消息失败: %v", err)
	}
	if len(sender.sent) != 1 || len(sender.sent[0].Segments) != 1 || sender.sent[0].Segments[0].Text != "你好世界" {
		t.Fatalf("出站剥除说话人前缀后回复不符: %+v", sender.sent)
	}
	win, err := memSvc.GetWindow(ctx, "80000000010")
	if err != nil || len(win) != 2 {
		t.Fatalf("会话窗口消息条数异常: len=%d err=%v", len(win), err)
	}
	if win[1].UserID != "80000000001" {
		t.Fatalf("第二条窗口消息 UserID 应为连接器 SelfID 80000000001，实际 %+v", win[1])
	}
}

func TestResolveAgentPlatformSeedAndPrecedence(t *testing.T) {
	ctx := context.Background()

	t.Run("升级或首启空配置自动seed为onebot且保留既有定时计划", func(t *testing.T) {
		store, err := sqlite.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()

		if err := store.UpsertPluginSchedule(ctx, entity.PluginSchedule{
			Plugin: "remind", ID: "s1", FireAt: 2000, GroupID: "123456", UserID: "10001", CreatedAt: 1000,
		}, 10, 10); err != nil {
			t.Fatal(err)
		}

		plat, seeded, cleared, err := resolveAgentPlatform(ctx, store, "", "")
		if err != nil {
			t.Fatalf("resolveAgentPlatform 失败: %v", err)
		}
		if plat != entity.PlatformOneBot || !seeded || cleared != 0 {
			t.Fatalf("got=(%q, seeded=%v, cleared=%d), want=(onebot, true, 0)", plat, seeded, cleared)
		}
		saved, err := store.GetAgentPlatform(ctx, config.DefaultAgentName)
		if err != nil || saved.Platform != entity.PlatformOneBot {
			t.Fatalf("DB agent_platform 记录不符: %+v err=%v", saved, err)
		}
		rem, err := store.ListPluginSchedules(ctx)
		if err != nil || len(rem) != 1 {
			t.Fatalf("默认 seed 为 onebot 时应完整保留存量定时计划，实际 len=%d err=%v", len(rem), err)
		}
	})

	t.Run("首启直接配置qqbot自动清理遗留定时计划并写入绑定", func(t *testing.T) {
		store, err := sqlite.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()

		for _, id := range []string{"s1", "s2"} {
			if err := store.UpsertPluginSchedule(ctx, entity.PluginSchedule{
				Plugin: "remind", ID: id, FireAt: 2000, GroupID: "123456", UserID: "10001", CreatedAt: 1000,
			}, 10, 10); err != nil {
				t.Fatal(err)
			}
		}

		plat, seeded, cleared, err := resolveAgentPlatform(ctx, store, "CustomAgent", entity.PlatformQQBot)
		if err != nil {
			t.Fatalf("resolveAgentPlatform 失败: %v", err)
		}
		if plat != entity.PlatformQQBot || !seeded || cleared != 2 {
			t.Fatalf("got=(%q, seeded=%v, cleared=%d), want=(qqbot, true, 2)", plat, seeded, cleared)
		}
		rem, err := store.ListPluginSchedules(ctx)
		if err != nil || len(rem) != 0 {
			t.Fatalf("首启非 onebot 后 plugin_schedules 应已清空，实际 %+v err=%v", rem, err)
		}
	})

	t.Run("DB已有记录优先于YAML且不误清定时计划", func(t *testing.T) {
		store, err := sqlite.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()

		if err := store.UpsertAgentPlatform(ctx, entity.AgentPlatform{
			Agent: "PlumeBot", Platform: entity.PlatformOneBot, UpdatedAt: 1700000000,
		}); err != nil {
			t.Fatal(err)
		}
		if err := store.UpsertPluginSchedule(ctx, entity.PluginSchedule{
			Plugin: "remind", ID: "keep1", FireAt: 3000, GroupID: "123456", UserID: "10001", CreatedAt: 1000,
		}, 10, 10); err != nil {
			t.Fatal(err)
		}

		// 即使 YAML 写了 qqbot，仍严格以 DB 的 onebot 为准。
		plat, seeded, cleared, err := resolveAgentPlatform(ctx, store, "PlumeBot", entity.PlatformQQBot)
		if err != nil {
			t.Fatalf("resolveAgentPlatform 失败: %v", err)
		}
		if plat != entity.PlatformOneBot || seeded || cleared != 0 {
			t.Fatalf("应以 DB 记录为准: got=(%q, seeded=%v, cleared=%d)", plat, seeded, cleared)
		}
		rem, _ := store.ListPluginSchedules(ctx)
		if len(rem) != 1 {
			t.Fatalf("未切换绑定时不应清理定时计划，实际 %+v", rem)
		}
	})

	t.Run("空库遇非法枚举拒绝且不破坏既有定时计划", func(t *testing.T) {
		store, err := sqlite.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()

		if err := store.UpsertPluginSchedule(ctx, entity.PluginSchedule{
			Plugin: "remind", ID: "keep", FireAt: 3000, GroupID: "123456", UserID: "10001", CreatedAt: 1000,
		}, 10, 10); err != nil {
			t.Fatal(err)
		}

		if _, _, _, err := resolveAgentPlatform(ctx, store, "PlumeBot", "wechat"); err == nil {
			t.Fatal("非法平台枚举应报错")
		}
		if _, err := store.GetAgentPlatform(ctx, "PlumeBot"); !errors.Is(err, entity.ErrNotFound) {
			t.Fatalf("报错时不应写入 agent_platform: %v", err)
		}
		rem, _ := store.ListPluginSchedules(ctx)
		if len(rem) != 1 {
			t.Fatalf("非法配置拒绝时不应误删定时计划，实际 %+v", rem)
		}
	})

	t.Run("连接器未注册或构造失败时不锁死DB且保留存量定时计划_改回配置即可自愈", func(t *testing.T) {
		store, err := sqlite.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()

		if err := store.UpsertPluginSchedule(ctx, entity.PluginSchedule{
			Plugin: "remind", ID: "legacy-ob", FireAt: 3000, GroupID: "123456", UserID: "10001", CreatedAt: 1000,
		}, 10, 10); err != nil {
			t.Fatal(err)
		}

		defReg, err := newDefaultConnectorRegistry()
		if err != nil {
			t.Fatal(err)
		}
		agentSvc := agent.NewAgentService(fakeAgent{reply: "ok"})
		memSvc := memory.NewMemoryService(memory.NewWindow(), store, fakeSummarizer{}, memory.BuilderConfig{AgentName: "PlumeBot", DefaultPersona: "测试"}, nil)
		ctrlSvc := control.NewControlService(config.ControlConfig{Mode: "mention"}, store)
		pluginSvc := plugin.NewPluginService(nil)

		// 1. 首次启动配置了 qqbot 但尚未填写凭证：构造报错，但不得提前清空定时计划或写入 agent_platform。
		_, _, _, _, err = resolveAndWireConnector(
			ctx,
			defReg,
			"PlumeBot",
			ConnectorDeps{
				Config:  config.Config{Bot: config.BotConfig{Name: "PlumeBot", Platform: entity.PlatformQQBot}},
				Storage: store,
			},
			store,
			agentSvc,
			memSvc,
			pluginSvc,
			ctrlSvc,
			event.SchedulerOptions{},
		)
		if err == nil {
			t.Fatal("缺少 qqbot 凭证时 resolveAndWireConnector 应返回错误")
		}
		if _, err := store.GetAgentPlatform(ctx, "PlumeBot"); !errors.Is(err, entity.ErrNotFound) {
			t.Fatalf("连接器构建失败时严禁将失败平台写入 agent_platform: %v", err)
		}
		rem, _ := store.ListPluginSchedules(ctx)
		if len(rem) != 1 {
			t.Fatalf("连接器构建失败时严禁清空既有定时计划，实际 %+v", rem)
		}

		// 2. 用户将配置文件改回 onebot 重启，无需手工执行 CLI 即可直接自愈并保留计划。
		conn, _, sched, _, err := resolveAndWireConnector(
			ctx,
			defReg,
			"PlumeBot",
			ConnectorDeps{
				Config:  config.Config{Bot: config.BotConfig{Name: "PlumeBot", Platform: entity.PlatformOneBot}},
				Storage: store,
			},
			store,
			agentSvc,
			memSvc,
			pluginSvc,
			ctrlSvc,
			event.SchedulerOptions{},
		)
		if err != nil {
			t.Fatalf("改回 onebot 后应自愈启动成功: %v", err)
		}
		defer conn.Close()
		defer sched.Close()

		saved, err := store.GetAgentPlatform(ctx, "PlumeBot")
		if err != nil || saved.Platform != entity.PlatformOneBot || saved.ActivePlatform != entity.PlatformOneBot {
			t.Fatalf("自愈启动后 DB 记录不符: %+v err=%v", saved, err)
		}
		rem, _ = store.ListPluginSchedules(ctx)
		if len(rem) != 1 {
			t.Fatalf("自愈启动 onebot 后既有定时计划应完好保留，实际 %+v", rem)
		}
	})

	t.Run("运行期bind切换后至重启间新增的残留定时计划在下次启动装配时被兜底清空", func(t *testing.T) {
		store, err := sqlite.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()

		// 模拟此前以 qqbot 运行（active_platform=qqbot），管理员在线执行了 --bind-platform onebot，
		// 但在旧 qqbot 进程退出前又产生了一条 800 号段定时计划。
		if _, _, err := store.ActivateAgentPlatform(ctx, "PlumeBot", entity.PlatformQQBot); err != nil {
			t.Fatal(err)
		}
		if _, err := switchAgentPlatform(ctx, store, "PlumeBot", entity.PlatformOneBot); err != nil {
			t.Fatal(err)
		}
		if err := store.UpsertPluginSchedule(ctx, entity.PluginSchedule{
			Plugin: "remind", ID: "race-800", FireAt: 3500, GroupID: "80000000001", UserID: "80000000002", CreatedAt: 1000,
		}, 10, 10); err != nil {
			t.Fatal(err)
		}

		defReg, _ := newDefaultConnectorRegistry()
		agentSvc := agent.NewAgentService(fakeAgent{reply: "ok"})
		memSvc := memory.NewMemoryService(memory.NewWindow(), store, fakeSummarizer{}, memory.BuilderConfig{AgentName: "PlumeBot", DefaultPersona: "测试"}, nil)
		ctrlSvc := control.NewControlService(config.ControlConfig{Mode: "mention"}, store)
		pluginSvc := plugin.NewPluginService(nil)

		conn, _, sched, _, err := resolveAndWireConnector(
			ctx,
			defReg,
			"PlumeBot",
			ConnectorDeps{
				Config:  config.Config{Bot: config.BotConfig{Name: "PlumeBot"}},
				Storage: store,
			},
			store,
			agentSvc,
			memSvc,
			pluginSvc,
			ctrlSvc,
			event.SchedulerOptions{},
		)
		if err != nil {
			t.Fatalf("resolveAndWireConnector 失败: %v", err)
		}
		defer conn.Close()
		defer sched.Close()

		rem, _ := store.ListPluginSchedules(ctx)
		if len(rem) != 0 {
			t.Fatalf("启动装配完成后不应残留跨平台竞态计划，实际 %+v", rem)
		}
	})
}

type orderedSchedulerCloser struct {
	mu    *sync.Mutex
	steps *[]string
}

func (o *orderedSchedulerCloser) Close() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	*o.steps = append(*o.steps, "scheduler_close")
	return nil
}

func TestDrainRuntimeOrder(t *testing.T) {
	var mu sync.Mutex
	var steps []string
	record := func(s string) {
		mu.Lock()
		steps = append(steps, s)
		mu.Unlock()
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	webSrv := &http.Server{Handler: http.NewServeMux()}
	go func() {
		_ = webSrv.Serve(ln)
	}()

	workerStarted := make(chan struct{})
	conn := &fakeManagedConnector{
		platform:      entity.PlatformQQBot,
		selfID:        "80000000001",
		workerStarted: workerStarted,
		workerDelay:   25 * time.Millisecond,
	}

	runCtx, runCancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() {
		err := conn.Run(runCtx)
		record("connector_run_drained")
		runDone <- err
	}()
	<-workerStarted

	sched := &orderedSchedulerCloser{mu: &mu, steps: &steps}
	wrappedConn := &closeRecordConnector{Connector: conn, record: record}

	drainRuntimeWithWeb(func(ctx context.Context) error {
		err := webSrv.Shutdown(ctx)
		record("web_shutdown")
		return err
	}, sched, runCancel, runDone, false, wrappedConn)

	want := "web_shutdown,scheduler_close,connector_run_drained,connector_close"
	if got := strings.Join(steps, ","); got != want {
		t.Fatalf("优雅关闭收敛顺序 = %q，期望 %q", got, want)
	}

	// 验证 main.go 中 drainRuntime 之后触发 defer Close() 的二次幂等契约：重复 Close 必须返回 nil。
	if err := sched.Close(); err != nil {
		t.Fatalf("scheduler 二次幂等 Close 不应报错: %v", err)
	}
	if err := wrappedConn.Close(); err != nil {
		t.Fatalf("connector 二次幂等 Close 不应报错: %v", err)
	}

	// 验证全端口占用导致 webSrv 为 (*http.Server)(nil) 时，drainRuntime 不会触发 typed-nil panic。
	var nilWeb *http.Server
	drainRuntime(nilWeb, nil, nil, nil, true, nil)
}

type closeRecordConnector struct {
	domain.Connector
	record func(string)
}

func (c *closeRecordConnector) Close() error {
	err := c.Connector.Close()
	c.record("connector_close")
	return err
}

func TestSeedAndLoadPlatformConfigs(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	yamlContent := `bot:
  name: PlumeBot
  self_id: "10001"
onebot:
  ws_url: ws://127.0.0.1:3001
  access_token: yaml-ob-token
qqbot:
  app_id: yaml-app-id
  client_secret: yaml-qq-secret
  sandbox: false
llm:
  models:
    - name: chat
      model: deepseek-chat
  chat_model: chat
`
	if err := os.WriteFile(cfgPath, []byte(yamlContent), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv(config.EnvSelfID, "99999")
	t.Setenv(config.EnvQQBotAppID, "env-app-id")
	t.Setenv(config.EnvQQBotSecret, "env-qq-secret")

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}

	dataDir := filepath.Join(dir, "data")
	store, err := sqlite.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// 1. 首启 Seed：DB 中只写入 YAML 原始值，环境变量覆盖值绝不落库；内存态叠加环境变量。
	if err := seedAndLoadPlatformConfigs(ctx, store, cfg); err != nil {
		t.Fatalf("seedAndLoadPlatformConfigs 失败: %v", err)
	}

	dbOB, err := store.GetPlatformConfig(ctx, entity.PlatformOneBot)
	if err != nil {
		t.Fatal(err)
	}
	if dbOB.OneBot.SelfID != "10001" || dbOB.OneBot.WsURL != "ws://127.0.0.1:3001" || dbOB.OneBot.AccessToken != "yaml-ob-token" {
		t.Fatalf("DB onebot Seed 应保留原始 YAML 值（禁止写入 env）, 实际: %+v", dbOB.OneBot)
	}
	dbQB, err := store.GetPlatformConfig(ctx, entity.PlatformQQBot)
	if err != nil {
		t.Fatal(err)
	}
	if dbQB.QQBot.AppID != "yaml-app-id" || dbQB.QQBot.ClientSecret != "yaml-qq-secret" || dbQB.QQBot.Sandbox {
		t.Fatalf("DB qqbot Seed 应保留原始 YAML 值（禁止写入 env）, 实际: %+v", dbQB.QQBot)
	}
	if cfg.Bot.SelfID != "99999" || cfg.QQBot.AppID != "env-app-id" || cfg.QQBot.ClientSecret != "env-qq-secret" {
		t.Fatalf("内存配置应叠加上环境变量, 实际: bot.self_id=%q qqbot=%+v", cfg.Bot.SelfID, cfg.QQBot)
	}

	// 2. 管理面更新 DB 配置且清空 env 后二次启动：优先使用 DB 配置（不被 YAML 覆盖）并能构造对应连接器。
	if err := store.UpsertPlatformConfig(ctx, entity.PlatformConfig{
		Platform: entity.PlatformQQBot,
		QQBot: entity.QQBotPlatformConfig{
			AppID:        "db-app-id",
			ClientSecret: "db-qq-secret",
			Sandbox:      true,
		},
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.EnvSelfID, "")
	t.Setenv(config.EnvQQBotAppID, "")
	t.Setenv(config.EnvQQBotSecret, "")

	cfg2, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedAndLoadPlatformConfigs(ctx, store, cfg2); err != nil {
		t.Fatalf("二次启动 seedAndLoadPlatformConfigs 失败: %v", err)
	}
	if cfg2.Bot.SelfID != "10001" {
		t.Fatalf("二次启动无 env 时应恢复 DB self_id 10001, 实际 %q", cfg2.Bot.SelfID)
	}
	if cfg2.QQBot.AppID != "db-app-id" || cfg2.QQBot.ClientSecret != "db-qq-secret" || !cfg2.QQBot.Sandbox {
		t.Fatalf("二次启动应以 DB platform_configs 为准, 实际: %+v", cfg2.QQBot)
	}

	// 3. 验证以 DB qqbot 配置经 resolveAndWireConnector 成功装配连接器。
	if _, err := store.SwitchAgentPlatform(ctx, "PlumeBot", entity.PlatformQQBot); err != nil {
		t.Fatal(err)
	}
	defReg, err := newDefaultConnectorRegistry()
	if err != nil {
		t.Fatal(err)
	}
	conn, _, sched, _, err := resolveAndWireConnector(
		ctx,
		defReg,
		"PlumeBot",
		ConnectorDeps{
			Config:  *cfg2,
			DataDir: dataDir,
			Storage: store,
		},
		store,
		agent.NewAgentService(fakeAgent{reply: "ok"}),
		memory.NewMemoryService(memory.NewWindow(), store, fakeSummarizer{}, memory.BuilderConfig{AgentName: "PlumeBot", DefaultPersona: "测试"}, nil),
		plugin.NewPluginService(nil),
		control.NewControlService(config.ControlConfig{Mode: "mention"}, store),
		event.SchedulerOptions{},
	)
	if err != nil {
		t.Fatalf("基于 DB platform_configs 装配 qqbot 失败: %v", err)
	}
	defer conn.Close()
	defer sched.Close()
	if conn.Platform() != entity.PlatformQQBot || conn.SelfID() != "80000000001" {
		t.Fatalf("装配后的连接器元信息不符: platform=%q selfID=%q", conn.Platform(), conn.SelfID())
	}
}
