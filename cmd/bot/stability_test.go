package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/imagecache"
	"plumebot/internal/infra/sqlite"
	"plumebot/internal/service/agent"
	"plumebot/internal/service/control"
	"plumebot/internal/service/event"
	"plumebot/internal/service/memory"
	"plumebot/internal/service/plugin"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
	"plumebot/pkg/ttlcache"
)

// ---------------------------------------------------------------------------
// 本地无外网确定性压测基础设施（时钟 / 测试桩 / 目录度量）
// ---------------------------------------------------------------------------

type virtualClock struct {
	mu  sync.RWMutex
	cur time.Time
}

func newVirtualClock(start time.Time) *virtualClock {
	return &virtualClock{cur: start}
}

func (c *virtualClock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cur
}

func (c *virtualClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cur = c.cur.Add(d)
	return c.cur
}

type countingAgent struct {
	calls atomic.Int64
}

func (a *countingAgent) Generate(_ context.Context, _ []entity.ChatMessage) (string, error) {
	n := a.calls.Add(1)
	return fmt.Sprintf("模拟回复-%d", n), nil
}

type countingSummarizer struct {
	calls   atomic.Int64
	onCall  func(ctx context.Context) error
	summary string
}

func (s *countingSummarizer) Summarize(ctx context.Context, _ string, _ string) (string, error) {
	n := s.calls.Add(1)
	if s.onCall != nil {
		if err := s.onCall(ctx); err != nil {
			return "", err
		}
	}
	text := s.summary
	if text == "" {
		text = fmt.Sprintf("第%d轮对话纪要", n)
	}
	b, _ := json.Marshal(map[string]any{
		"summary":   text,
		"keywords":  []string{"压测", "稳定"},
		"decisions": []string{"保持有界"},
	})
	return string(b), nil
}

type countingSender struct {
	sent atomic.Int64
}

func (s *countingSender) Send(_ context.Context, _ entity.Reply) error {
	s.sent.Add(1)
	return nil
}

type mockSessionContextProvider struct {
	sender domain.Sender
}

func (p *mockSessionContextProvider) SessionContext(ctx context.Context, _ entity.Session) context.Context {
	if p.sender != nil {
		return domain.WithSender(ctx, p.sender)
	}
	return ctx
}

type mockPluginClient struct {
	calls atomic.Int64
}

func (p *mockPluginClient) Execute(_ context.Context, req entity.PluginRequest) (entity.PluginResult, error) {
	p.calls.Add(1)
	return entity.PluginResult{
		Reply: &entity.Reply{
			Segments: []entity.Segment{{
				Kind: entity.SegmentKindText,
				Text: "echo:" + strings.Join(req.Args, " "),
			}},
		},
	}, nil
}

func (p *mockPluginClient) Close() {}

// cachingMockDescriber 模拟带有限容量 LRU 缓存与失败冷却表的视觉描述器，
// 读取本地 image_cache 文件验证磁盘清理与优雅降级不断链语义。
type cachingMockDescriber struct {
	nowFn      func() time.Time
	mu         sync.Mutex
	cache      *ttlcache.Cache[string, string]
	fails      map[string]time.Time
	maxEntries int
	modelCalls atomic.Int64
	cooldown   time.Duration
}

func newCachingMockDescriber(maxEntries int, cooldown time.Duration, nowFn func() time.Time) *cachingMockDescriber {
	return &cachingMockDescriber{
		nowFn: nowFn,
		cache: ttlcache.New[string, string](ttlcache.Options[string, string]{
			MaxEntries: maxEntries,
			Now:        nowFn,
		}),
		fails:      make(map[string]time.Time),
		maxEntries: maxEntries,
		cooldown:   cooldown,
	}
}

func (d *cachingMockDescriber) Describe(_ context.Context, part entity.ContentPart) (string, error) {
	key := part.FileHash
	if key == "" {
		key = "url:" + part.URL
	}
	now := d.nowFn()

	d.mu.Lock()
	if desc, ok := d.cache.Get(key); ok {
		d.mu.Unlock()
		return desc, nil
	}
	for k, until := range d.fails {
		if !now.Before(until) {
			delete(d.fails, k)
		}
	}
	if until, cooled := d.fails[key]; cooled && now.Before(until) {
		d.mu.Unlock()
		return "", errors.New("描述在冷却期内")
	}
	d.mu.Unlock()

	d.modelCalls.Add(1)
	if part.URL != "" {
		raw, err := os.ReadFile(part.URL)
		if err != nil || len(raw) == 0 {
			d.mu.Lock()
			if _, exists := d.fails[key]; exists || d.maxEntries <= 0 || len(d.fails) < d.maxEntries {
				d.fails[key] = now.Add(d.cooldown)
			}
			d.mu.Unlock()
			if err != nil {
				return "", err
			}
			return "", errors.New("空图片文件")
		}
	}

	desc := "图片内容:" + key
	d.mu.Lock()
	d.cache.Set(key, desc)
	delete(d.fails, key)
	d.mu.Unlock()
	return desc, nil
}

func newEchoPluginService(t testing.TB) (*plugin.PluginService, *mockPluginClient) {
	t.Helper()
	pluginRoot := filepath.Join(t.TempDir(), "plugins")
	echoDir := filepath.Join(pluginRoot, "echo")
	if err := os.MkdirAll(echoDir, 0o755); err != nil {
		t.Fatalf("创建测试插件目录失败: %v", err)
	}
	meta := `{"name":"echo","path":"echo.exe","commands":["echo"],"description":"压测回显插件"}`
	if err := os.WriteFile(filepath.Join(echoDir, "plugin.json"), []byte(meta), 0o644); err != nil {
		t.Fatalf("写入 plugin.json 失败: %v", err)
	}
	client := &mockPluginClient{}
	svc := plugin.NewPluginService(func(_ string) (plugin.PluginClient, error) {
		return client, nil
	})
	if err := svc.Discover(pluginRoot); err != nil {
		t.Fatalf("加载测试插件失败: %v", err)
	}
	return svc, client
}

func measureImageCache(dataDir string) (files int, totalBytes int64, emptyFiles int, err error) {
	cacheDir := filepath.Join(dataDir, "image_cache")
	entries, err := os.ReadDir(cacheDir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, 0, 0, nil
	}
	if err != nil {
		return 0, 0, 0, err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, ierr := entry.Info()
		if ierr != nil {
			return files, totalBytes, emptyFiles, ierr
		}
		files++
		totalBytes += info.Size()
		if info.Size() == 0 {
			emptyFiles++
		}
	}
	return files, totalBytes, emptyFiles, nil
}

func measureSQLiteFiles(dataDir string) int64 {
	var total int64
	for _, name := range []string{"plumebot.db", "plumebot.db-wal", "plumebot.db-shm"} {
		if info, err := os.Stat(filepath.Join(dataDir, name)); err == nil {
			total += info.Size()
		}
	}
	return total
}

func waitGoroutineConverge(baseline int, slack int, timeout time.Duration) (int, bool) {
	deadline := time.Now().Add(timeout)
	for {
		runtime.GC()
		cur := runtime.NumGoroutine()
		if cur <= baseline+slack {
			return cur, true
		}
		if time.Now().After(deadline) {
			return cur, false
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// ---------------------------------------------------------------------------
// 1. 生命周期接线测试：启动清理 image_cache + 停机逆序排空 MemoryService
// ---------------------------------------------------------------------------

func TestLifecycleStartupPruneAndShutdownDrainOrder(t *testing.T) {
	logger.Init(logger.Config{Level: "error", Dir: t.TempDir()})
	defer func() { _ = logger.Close() }()

	// Part A: 启动期 pruneImageCacheOnStart 清理超龄/超限文件并保留最新图
	clk := newVirtualClock(time.Date(2026, 11, 29, 10, 0, 0, 0, time.Local))
	imgDir := t.TempDir()
	imgCache := imagecache.New(
		imgDir,
		imagecache.WithMaxAge(1*time.Hour),
		imagecache.WithMaxFiles(2),
		imagecache.WithPrunePolicy(0, 0),
		imagecache.WithNow(clk.Now),
	)
	oldPath, err := imgCache.Save([]byte("old-image-payload"))
	if err != nil {
		t.Fatalf("保存旧图失败: %v", err)
	}
	clk.Advance(2 * time.Hour)
	newPath1, err := imgCache.Save([]byte("fresh-image-1"))
	if err != nil {
		t.Fatalf("保存新图 1 失败: %v", err)
	}
	newPath2, err := imgCache.Save([]byte("fresh-image-2"))
	if err != nil {
		t.Fatalf("保存新图 2 失败: %v", err)
	}

	// 启动期调用主程序辅助接线（传入 nil 也不应 panic）。
	pruneImageCacheOnStart(nil)
	pruneImageCacheOnStart(imgCache)

	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("启动清理应删除超龄图片 %s, err=%v", oldPath, err)
	}
	for _, keep := range []string{newPath1, newPath2} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("启动清理不应删除有效新图 %s: %v", keep, err)
		}
	}

	// Part B: 停机链路：在途慢速压缩排空 → 热链未归档摘要安全 Flush → 关闭 SQLite → 重启完整回灌
	dataDir := t.TempDir()
	store, err := sqlite.Open(dataDir)
	if err != nil {
		t.Fatalf("打开 SQLite 失败: %v", err)
	}

	compStarted := make(chan struct{})
	releaseComp := make(chan struct{})
	sum := &countingSummarizer{
		summary: "停机前未归档但已排空落盘的摘要",
		onCall: func(callCtx context.Context) error {
			close(compStarted)
			select {
			case <-releaseComp:
				return nil
			case <-callCtx.Done():
				return callCtx.Err()
			}
		},
	}

	memSvc := memory.NewMemoryServiceWithOptions(
		memory.NewWindow(),
		store,
		sum,
		memory.BuilderConfig{AgentName: "PlumeBot"},
		nil,
		memory.WithServiceDrainTimeout(3*time.Second),
	)

	ctx := context.Background()
	connCtx, connCancel := context.WithCancel(ctx)
	for i := 0; i < memory.WindowCap; i++ {
		msg := entity.Message{
			MessageID:   fmt.Sprintf("drain-m-%d", i),
			GroupID:     "g_drain",
			UserID:      "u1",
			MessageType: "group",
			Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: fmt.Sprintf("停机测试消息 %d", i)}},
			Timestamp:   clk.Now().Unix() + int64(i),
		}
		full, perr := memSvc.PersistMessage(connCtx, msg)
		if perr != nil {
			t.Fatalf("写入消息失败: %v", perr)
		}
		if full && i == memory.WindowCap-1 {
			memSvc.Compress(connCtx, msg)
		}
	}

	select {
	case <-compStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("等待异步压缩协程进入摘要器超时")
	}

	// 先模拟入口停止（drainRuntimeWithWeb 取消连接器入口 connCtx），
	// 验证在途异步压缩不被上游 ctx 取消中断，随后调用 closeMemoryService → store.Close 完成排空与刷盘。
	drainRuntimeWithWeb(nil, nil, connCancel, nil, true, nil)

	closeDone := make(chan struct{})
	go func() {
		defer close(closeDone)
		closeMemoryService(nil)
		closeMemoryService(memSvc)
	}()

	time.Sleep(40 * time.Millisecond)
	close(releaseComp)

	select {
	case <-closeDone:
	case <-time.After(3 * time.Second):
		t.Fatal("closeMemoryService 未能及时完成在途压缩排空")
	}

	if err := store.Close(); err != nil {
		t.Fatalf("排空记忆服务后关闭 SQLite 不应报错: %v", err)
	}

	// 重启重开 SQLite 验证刚刚在途生成的摘要已由 closeMemoryService 安全刷盘。
	reopened, err := sqlite.Open(dataDir)
	if err != nil {
		t.Fatalf("重开 SQLite 失败: %v", err)
	}
	defer reopened.Close()

	reloadedSvc := memory.NewMemoryService(memory.NewWindow(), reopened, nil, memory.BuilderConfig{AgentName: "PlumeBot"})
	gotSums := reloadedSvc.GetSummaries(ctx, "g_drain")
	if len(gotSums) != 1 || gotSums[0].Text != "停机前未归档但已排空落盘的摘要" {
		t.Fatalf("重启后应从 SQLite 完整回灌停机前刷盘的摘要, got=%+v", gotSums)
	}
}

// ---------------------------------------------------------------------------
// 2. 第一层：日常确定性高并发回归压测（纳入 go test -race ./...，耗时 < 5s）
// ---------------------------------------------------------------------------

func TestStabilityHighConcurrencyDeterministic(t *testing.T) {
	logger.Init(logger.Config{Level: "error", Dir: t.TempDir()})
	defer func() { _ = logger.Close() }()

	// 在启动测试自身后台组件前记录协程基线。
	baseGoroutines := runtime.NumGoroutine()

	clk := newVirtualClock(time.Date(2026, 11, 29, 12, 0, 0, 0, time.Local))
	dataDir := t.TempDir()
	store, err := sqlite.Open(dataDir)
	if err != nil {
		t.Fatalf("打开 SQLite 失败: %v", err)
	}
	closedStore := false
	defer func() {
		if !closedStore {
			_ = store.Close()
		}
	}()

	const (
		maxWinSessions   = 32
		maxProfEntries   = 24
		maxSumSessions   = 16
		maxCtrlCfgCache  = 24
		maxRateLimitCaps = 32
		maxImgFiles      = 12
		maxImgBytes      = int64(32 * 1024)
	)

	imgCache := imagecache.New(
		dataDir,
		imagecache.WithMaxAge(10*time.Minute),
		imagecache.WithMaxFiles(maxImgFiles),
		imagecache.WithMaxBytes(maxImgBytes),
		imagecache.WithPrunePolicy(5*time.Minute, 8),
		imagecache.WithNow(clk.Now),
	)

	win := memory.NewWindow(
		memory.WithWindowBounds(30*time.Minute, maxWinSessions),
		memory.WithWindowClock(clk.Now),
	)
	mockAgent := &countingAgent{}
	mockSum := &countingSummarizer{}
	mockDesc := newCachingMockDescriber(64, 60*time.Second, clk.Now)
	mockSender := &countingSender{}

	memSvc := memory.NewMemoryServiceWithOptions(
		win,
		store,
		mockSum,
		memory.BuilderConfig{
			AgentName:      "PlumeBot",
			DefaultPersona: "稳定压测默认人设",
			Prompt: config.PromptConfig{
				FactsPerMember:       5,
				JargonCap:            5,
				DescribeRecentRounds: 3,
				DescribePerTurnCap:   2,
			},
		},
		mockDesc,
		memory.WithServiceClock(clk.Now),
		memory.WithProfileBounds(20*time.Minute, maxProfEntries),
		memory.WithSummaryBounds(30*time.Minute, maxSumSessions),
		memory.WithServiceDrainTimeout(3*time.Second),
	)

	ctrlSvc := control.NewControlService(
		config.ControlConfig{
			Mode: "auto",
			State: config.ControlStateConfig{
				EnergyMax:         100,
				EnergyCost:        5,
				EnergyRecover:     5,
				EnergyThreshold:   10,
				CooldownSeconds:   60,
				ConsecutiveLimit:  5,
				RestSeconds:       300,
				ShortMessageChars: 4,
			},
		},
		store,
		control.WithClock(clk.Now),
		control.WithGroupConfigCacheBounds(30*time.Second, maxCtrlCfgCache),
	)

	pluginSvc, pluginClient := newEchoPluginService(t)
	agentSvc := agent.NewAgentService(mockAgent)

	eventSvc := event.NewEventService(
		agentSvc,
		memSvc,
		pluginSvc,
		ctrlSvc,
		config.MiddlewareConfig{
			RateLimit: config.RateLimitConfig{
				Rate:           5000,
				Burst:          1000,
				MaxWaitSeconds: 1,
			},
			SensitiveWords: []string{"违禁词alpha"},
		},
		"999001",
		"PlumeBot",
		event.WithRateLimiterBounds(15*time.Minute, maxRateLimitCaps),
		event.WithRateLimiterClock(clk.Now),
	)

	scheduler := event.NewPluginScheduler(
		store,
		pluginSvc,
		&mockSessionContextProvider{sender: mockSender},
		eventSvc,
		event.SchedulerOptions{
			Clock:        clk,
			PollInterval: 50 * time.Millisecond,
		},
	)
	eventSvc.SetScheduler(scheduler)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	scheduler.Start(ctx)

	// 装配管理后端处理器（纯 httptest，零端口绑定）并注册管理员拿 JWT Token。
	adminCfg := config.Config{
		Admin: config.AdminConfig{
			Enabled:         true,
			Port:            config.DefaultAdminPort,
			JWTSecret:       "stability-test-jwt-secret",
			TokenTTLSeconds: 3600,
			WebDir:          t.TempDir(),
		},
	}
	adminHandler := buildAdminWebHandler(
		adminCfg,
		adminCfg,
		entity.PlatformOneBot,
		entity.PlatformOneBot,
		dataDir,
		filepath.Join(t.TempDir(), "bot.exe"),
		store,
		memSvc,
		ctrlSvc,
		nil,
		nil,
		nil,
		nil,
	)

	regBody, _ := json.Marshal(map[string]string{"username": "admin", "password": "password123"})
	regReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", bytes.NewReader(regBody))
	regReq.Header.Set("Content-Type", "application/json")
	regW := httptest.NewRecorder()
	adminHandler.ServeHTTP(regW, regReq)
	if regW.Code != http.StatusOK {
		t.Fatalf("注册管理员失败 status=%d body=%s", regW.Code, regW.Body.String())
	}
	var regResp struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(regW.Body.Bytes(), &regResp); err != nil || regResp.Data.Token == "" {
		t.Fatalf("解析管理员 token 失败: err=%v body=%s", err, regW.Body.String())
	}
	jwtToken := regResp.Data.Token

	// 2A. 混合高并发波次：24 协程横跨 220 个动态群/私聊发送各类消息 + 并发同图去重落盘 + 管理面并发改删配置
	sendWithCtx := func(msg entity.Message) error {
		sctx := domain.WithSender(ctx, mockSender)
		return eventSvc.HandleMessage(sctx, msg)
	}

	sharedImg := bytes.Repeat([]byte("A"), 2048)
	sharedImgSum := md5.Sum(sharedImg)
	sharedImgHash := hex.EncodeToString(sharedImgSum[:])

	var sensitiveHits atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < 24; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				sessionIdx := (workerID*17 + i) % 220
				isPrivate := sessionIdx%5 == 0
				gid := fmt.Sprintf("g_dyn_%03d", sessionIdx)
				uid := fmt.Sprintf("u_%03d", sessionIdx%90)
				msgType := "group"
				if isPrivate {
					gid = ""
					msgType = "private"
				}

				switch i % 6 {
				case 0:
					// 并发保存同一内容图片（验证原子去重）并发送 @bot 图片消息
					imgPath, serr := imgCache.Save(sharedImg)
					if serr != nil {
						t.Errorf("并发保存共享图片失败: %v", serr)
						continue
					}
					msg := entity.Message{
						MessageID:   fmt.Sprintf("w%d-img-%d", workerID, i),
						GroupID:     gid,
						UserID:      uid,
						SenderName:  "测试用户",
						MessageType: msgType,
						Mentioned:   true,
						Parts: []entity.ContentPart{
							{Type: entity.PartTypeText, Text: "看看这张图"},
							{Type: entity.PartTypeImage, URL: imgPath, FileHash: sharedImgHash},
						},
						Timestamp: clk.Now().Unix(),
					}
					if err := sendWithCtx(msg); err != nil {
						t.Errorf("处理图片消息失败: %v", err)
					}
				case 1:
					// 不同内容的 4KiB 图片，触发 imagecache MaxFiles/MaxBytes 淘汰
					payload := make([]byte, 4096)
					copy(payload, fmt.Sprintf("unique-img-%d-%d", workerID, i))
					imgPath, serr := imgCache.Save(payload)
					if serr != nil {
						t.Errorf("保存独立图片失败: %v", serr)
						continue
					}
					sum := md5.Sum(payload)
					msg := entity.Message{
						MessageID:   fmt.Sprintf("w%d-uimg-%d", workerID, i),
						GroupID:     gid,
						UserID:      uid,
						MessageType: msgType,
						Mentioned:   false,
						Parts: []entity.ContentPart{
							{Type: entity.PartTypeText, Text: "这是一条附带新图片的足够长群消息"},
							{Type: entity.PartTypeImage, URL: imgPath, FileHash: hex.EncodeToString(sum[:])},
						},
						Timestamp: clk.Now().Unix(),
					}
					if err := sendWithCtx(msg); err != nil {
						t.Errorf("处理独立图片消息失败: %v", err)
					}
				case 2:
					// 插件命令消息
					msg := entity.Message{
						MessageID:   fmt.Sprintf("w%d-cmd-%d", workerID, i),
						GroupID:     gid,
						UserID:      uid,
						MessageType: msgType,
						Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "/echo hi"}},
						Timestamp:   clk.Now().Unix(),
					}
					if err := sendWithCtx(msg); err != nil {
						t.Errorf("处理命令消息失败: %v", err)
					}
				case 3:
					// 敏感词拦截消息
					msg := entity.Message{
						MessageID:   fmt.Sprintf("w%d-sw-%d", workerID, i),
						GroupID:     gid,
						UserID:      uid,
						MessageType: msgType,
						Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "包含 违禁词alpha 的测试消息"}},
						Timestamp:   clk.Now().Unix(),
					}
					err := sendWithCtx(msg)
					if !errors.Is(err, entity.ErrSensitiveWord) {
						t.Errorf("敏感词消息应返回 ErrSensitiveWord, 实际: %v", err)
					} else {
						sensitiveHits.Add(1)
					}
				case 4:
					// 短消息（不触发 auto）
					msg := entity.Message{
						MessageID:   fmt.Sprintf("w%d-short-%d", workerID, i),
						GroupID:     gid,
						UserID:      uid,
						MessageType: msgType,
						Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "啊"}},
						Timestamp:   clk.Now().Unix(),
					}
					if err := sendWithCtx(msg); err != nil {
						t.Errorf("处理短消息失败: %v", err)
					}
				default:
					// 普通长消息（经过 control 规则 + 窗口 + 画像缓存）
					msg := entity.Message{
						MessageID:   fmt.Sprintf("w%d-txt-%d", workerID, i),
						GroupID:     gid,
						UserID:      uid,
						SenderName:  "群友",
						MessageType: msgType,
						Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "这是一条用于并发稳定性压测的正常长消息"}},
						Timestamp:   clk.Now().Unix(),
					}
					if err := sendWithCtx(msg); err != nil {
						t.Errorf("处理普通消息失败: %v", err)
					}
				}
			}
		}(w)
	}

	// 并发驱动管理面写/删 group_config 与 group_profile 触发缓存失效竞态检查
	for a := 0; a < 4; a++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				gid := fmt.Sprintf("g_dyn_%03d", (id*7+i)%30)
				remoteIP := fmt.Sprintf("10.0.%d.%d:12345", id, i+1)
				cfgBody, _ := json.Marshal(map[string]any{"mode": "auto", "group_mgmt_enabled": 1})
				req := httptest.NewRequest(http.MethodPut, "/api/v1/groups/"+gid+"/config", bytes.NewReader(cfgBody))
				req.RemoteAddr = remoteIP
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+jwtToken)
				rw := httptest.NewRecorder()
				adminHandler.ServeHTTP(rw, req)
				if rw.Code != http.StatusOK {
					t.Errorf("并发 PUT group_config 失败: status=%d body=%s", rw.Code, rw.Body.String())
				}

				if i%3 == 0 {
					delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/groups/"+gid+"/config", nil)
					delReq.RemoteAddr = remoteIP
					delReq.Header.Set("Authorization", "Bearer "+jwtToken)
					dw := httptest.NewRecorder()
					adminHandler.ServeHTTP(dw, delReq)
					if dw.Code != http.StatusOK && dw.Code != http.StatusNotFound {
						t.Errorf("并发 DELETE group_config 失败: status=%d body=%s", dw.Code, dw.Body.String())
					}
				}

				profBody, _ := json.Marshal(map[string]any{
					"culture":      fmt.Sprintf("文化-%d-%d", id, i),
					"active_hours": "全天",
					"topics":       []string{"测试"},
				})
				preq := httptest.NewRequest(http.MethodPut, "/api/v1/groups/"+gid+"/profile", bytes.NewReader(profBody))
				preq.RemoteAddr = remoteIP
				preq.Header.Set("Content-Type", "application/json")
				preq.Header.Set("Authorization", "Bearer "+jwtToken)
				pw := httptest.NewRecorder()
				adminHandler.ServeHTTP(pw, preq)
				if pw.Code != http.StatusOK {
					t.Errorf("并发 PUT group_profile 失败: status=%d body=%s", pw.Code, pw.Body.String())
				}
			}
		}(a)
	}
	wg.Wait()

	if sensitiveHits.Load() == 0 {
		t.Fatal("并发压测应触发至少 1 次敏感词拦截")
	}
	if pluginClient.calls.Load() == 0 {
		t.Fatal("并发压测应触发至少 1 次插件命令调用")
	}

	// 2B. 多轮满窗压缩 + 二级融合 + 并发满窗防重入验证
	// 对 g_compress_hot 连续投喂 6 轮满窗消息，触发 6 次一级压缩并越过 SummaryCap=5 触发二级融合（Fused=true）。
	beforeFuseCalls := mockSum.calls.Load()
	for round := 0; round < 6; round++ {
		for i := 0; i < memory.WindowCap; i++ {
			msg := entity.Message{
				MessageID:   fmt.Sprintf("hot-r%d-m%d", round, i),
				GroupID:     "g_compress_hot",
				UserID:      "u_hot",
				MessageType: "group",
				Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: fmt.Sprintf("热群第%d轮消息%d", round, i)}},
				Timestamp:   clk.Now().Unix() + int64(round*200+i),
			}
			full, err := memSvc.PersistMessage(ctx, msg)
			if err != nil {
				t.Fatalf("写入热群消息失败: %v", err)
			}
			if full && i == memory.WindowCap-1 {
				// 同一满窗点并发触发 5 次 Compress，验证防重入只调用 1 次 Summarizer（6 轮触发二级融合会多 1 次融合调用）。
				var cwg sync.WaitGroup
				for k := 0; k < 5; k++ {
					cwg.Add(1)
					go func() {
						defer cwg.Done()
						memSvc.Compress(ctx, msg)
					}()
				}
				cwg.Wait()
				memSvc.WaitCompression()
			}
		}
	}
	hotSums := memSvc.GetSummaries(ctx, "g_compress_hot")
	if len(hotSums) != 1 || !hotSums[0].Fused {
		t.Fatalf("连续 6 轮压缩应触发二级融合并收敛为 1 条 Fused=true 摘要, got=%+v", hotSums)
	}
	// 6 次一级压缩 + 1 次二级融合 = 7 次 Summarizer 调用（并发触发没有产生重复压缩）。
	if delta := mockSum.calls.Load() - beforeFuseCalls; delta != 7 {
		t.Fatalf("6 轮并发触发压缩应恰好调用 7 次 Summarizer（6一级+1融合），实际 %d", delta)
	}

	// 为 g_sum_evict 触发 1 次一级压缩（热链内仅 1 条未融合摘要），用于随后验证淘汰前归档与重加载 seq 单调递增。
	for i := 0; i < memory.WindowCap; i++ {
		msg := entity.Message{
			MessageID:   fmt.Sprintf("evict-r0-m%d", i),
			GroupID:     "g_sum_evict",
			UserID:      "u_evict",
			MessageType: "group",
			Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: fmt.Sprintf("淘汰重加载验证消息 %d", i)}},
			Timestamp:   clk.Now().Unix() + int64(i),
		}
		full, err := memSvc.PersistMessage(ctx, msg)
		if err != nil {
			t.Fatalf("写入 g_sum_evict 消息失败: %v", err)
		}
		if full && i == memory.WindowCap-1 {
			memSvc.Compress(ctx, msg)
		}
	}
	memSvc.WaitCompression()
	evictBefore := memSvc.GetSummaries(ctx, "g_sum_evict")
	if len(evictBefore) != 1 {
		t.Fatalf("g_sum_evict 压缩后应有 1 条摘要, 实际 %d", len(evictBefore))
	}
	prevSeq := evictBefore[0].Seq

	// 2C. API 频控与预算守恒专项验证
	// (1) 独立紧预算限流验证：Burst=2, Rate=0.001/s，并发 6 条同群消息仅 2 条放行且被限流消息不调用 Agent。
	tightAgent := &countingAgent{}
	tightSender := &countingSender{}
	tightCtrl := control.NewControlService(config.ControlConfig{Mode: "mention"}, store, control.WithClock(clk.Now))
	tightEvent := event.NewEventService(
		agent.NewAgentService(tightAgent),
		memSvc,
		pluginSvc,
		tightCtrl,
		config.MiddlewareConfig{
			RateLimit: config.RateLimitConfig{Rate: 0.001, Burst: 2, MaxWaitSeconds: 1},
		},
		"999001",
		"PlumeBot",
	)
	var tightAllowed, tightLimited atomic.Int64
	var tightWG sync.WaitGroup
	for i := 0; i < 6; i++ {
		tightWG.Add(1)
		go func(idx int) {
			defer tightWG.Done()
			err := tightEvent.HandleMessage(domain.WithSender(ctx, tightSender), entity.Message{
				MessageID:   fmt.Sprintf("tight-%d", idx),
				GroupID:     "g_tight_rl",
				UserID:      "u_rl",
				MessageType: "group",
				Mentioned:   true,
				Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "限流验证消息"}},
				Timestamp:   clk.Now().Unix(),
			})
			switch {
			case err == nil:
				tightAllowed.Add(1)
			case errors.Is(err, entity.ErrRateLimited):
				tightLimited.Add(1)
			default:
				t.Errorf("紧限流测试出现意外错误: %v", err)
			}
		}(i)
	}
	tightWG.Wait()
	if tightAllowed.Load() != 2 || tightLimited.Load() != 4 || tightAgent.calls.Load() != 2 {
		t.Fatalf("紧限流预算守恒失败: allowed=%d limited=%d agentCalls=%d (期望 2/4/2)",
			tightAllowed.Load(), tightLimited.Load(), tightAgent.calls.Load())
	}

	// (2) auto 模式冷却规则约束：同一群连续 8 条普通长消息，仅第 1 条触发 Agent。
	beforeCooldownAgent := mockAgent.calls.Load()
	for i := 0; i < 8; i++ {
		err := sendWithCtx(entity.Message{
			MessageID:   fmt.Sprintf("cd-%d", i),
			GroupID:     "g_cooldown_check",
			UserID:      "u_cd",
			MessageType: "group",
			Mentioned:   false,
			Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "这是一条校验冷却拦截的足够长消息"}},
			Timestamp:   clk.Now().Unix() + int64(i),
		})
		if err != nil {
			t.Fatalf("冷却检查消息处理报错: %v", err)
		}
	}
	if delta := mockAgent.calls.Load() - beforeCooldownAgent; delta != 1 {
		t.Fatalf("auto 冷却群连续 8 条普通消息应只调用 1 次 Agent，实际 %d 次", delta)
	}

	// (3) 图片描述缓存命中 + 失败冷却期不重复调用视觉模型 + 失效文件优雅回退 [图片] 不断链
	sharedCheckPath, err := imgCache.Save(sharedImg)
	if err != nil {
		t.Fatalf("获取共享图路径失败: %v", err)
	}
	descBefore := mockDesc.modelCalls.Load()
	for i := 0; i < 3; i++ {
		_, berr := memSvc.BuildMessages(ctx, entity.Message{
			MessageID:   fmt.Sprintf("desc-hit-%d", i),
			GroupID:     "g_desc_check",
			UserID:      "u_d",
			MessageType: "group",
			Parts:       []entity.ContentPart{{Type: entity.PartTypeImage, URL: sharedCheckPath, FileHash: sharedImgHash}},
			Timestamp:   clk.Now().Unix(),
		}, "999001")
		if berr != nil {
			t.Fatalf("BuildMessages 图片缓存检查报错: %v", berr)
		}
	}
	if delta := mockDesc.modelCalls.Load() - descBefore; delta > 1 {
		t.Fatalf("同 FileHash 图片连续 3 次描述应最多调用 1 次视觉模型，实际 %d", delta)
	}

	missingPart := entity.ContentPart{
		Type:     entity.PartTypeImage,
		URL:      filepath.Join(dataDir, "image_cache", strings.Repeat("f", 32)),
		FileHash: strings.Repeat("f", 32),
	}
	missDescBefore := mockDesc.modelCalls.Load()
	for i := 0; i < 3; i++ {
		msgs, berr := memSvc.BuildMessages(ctx, entity.Message{
			MessageID:   fmt.Sprintf("desc-miss-%d", i),
			GroupID:     "g_desc_miss",
			UserID:      "u_d",
			MessageType: "group",
			Parts:       []entity.ContentPart{missingPart},
			Timestamp:   clk.Now().Unix(),
		}, "999001")
		if berr != nil {
			t.Fatalf("损坏/已清理图片不应导致 BuildMessages 报错: %v", berr)
		}
		lastText := msgs[len(msgs)-1].Parts[0].Text
		if !strings.Contains(lastText, "[图片]") {
			t.Fatalf("损坏/已清理图片应降级为 [图片] 占位，实际: %q", lastText)
		}
	}
	if delta := mockDesc.modelCalls.Load() - missDescBefore; delta != 1 {
		t.Fatalf("失效图片冷却期内连续 3 次组装应只触发 1 次底层描述尝试，实际 %d", delta)
	}

	// (4) 验证管理面改/删 group_config 与 group_profile 即时生效
	if dec, derr := ctrlSvc.ShouldReply(ctx, entity.Message{
		MessageID:   "adm-check-1",
		GroupID:     "g_admin_sync",
		UserID:      "u1",
		MessageType: "group",
		Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "验证管理面配置即时失效的群消息"}},
	}); derr != nil || !dec.Reply {
		t.Fatalf("初始全局 auto 模式下应触发回复, dec=%+v err=%v", dec, derr)
	}
	putMention, _ := json.Marshal(map[string]any{"mode": "mention", "group_mgmt_enabled": 1})
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/groups/g_admin_sync/config", bytes.NewReader(putMention))
	putReq.RemoteAddr = "10.9.9.9:12345"
	putReq.Header.Set("Content-Type", "application/json")
	putReq.Header.Set("Authorization", "Bearer "+jwtToken)
	putW := httptest.NewRecorder()
	adminHandler.ServeHTTP(putW, putReq)
	if putW.Code != http.StatusOK {
		t.Fatalf("管理面切换 mention 失败: status=%d body=%s", putW.Code, putW.Body.String())
	}
	if dec, derr := ctrlSvc.ShouldReply(ctx, entity.Message{
		MessageID:   "adm-check-2",
		GroupID:     "g_admin_sync",
		UserID:      "u1",
		MessageType: "group",
		Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "管理面切 mention 后应立即拦截"}},
	}); derr != nil || dec.Reply {
		t.Fatalf("管理面切为 mention 后应 0ms 即时生效拦截, dec=%+v err=%v", dec, derr)
	}

	// 2D. 四大硬指标断言（一）：运行态有界上限 + 时钟推进清扫归零 + 归档回灌与 seq 单调递增
	if got := win.SessionCount(); got > maxWinSessions {
		t.Fatalf("Window 会话数超上限: got=%d max=%d", got, maxWinSessions)
	}
	if got := memSvc.ProfileCacheLen(); got > maxProfEntries {
		t.Fatalf("ProfileCache 条目数超上限: got=%d max=%d", got, maxProfEntries)
	}
	if got := memSvc.SummarySessionCount(); got > maxSumSessions {
		t.Fatalf("SummaryStore 会话数超上限: got=%d max=%d", got, maxSumSessions)
	}
	if got := ctrlSvc.GroupConfigCacheLen(); got > maxCtrlCfgCache {
		t.Fatalf("group_config 缓存条目数超上限: got=%d max=%d", got, maxCtrlCfgCache)
	}
	if got := eventSvc.RateLimiterLen(); got > maxRateLimitCaps {
		t.Fatalf("rateLimiter 缓存桶数超上限: got=%d max=%d", got, maxRateLimitCaps)
	}
	if got := ctrlSvc.ActiveLockCount(); got != 0 {
		t.Fatalf("无并发持有者时 ControlService.ActiveLockCount 应为 0, 实际 %d", got)
	}

	// 磁盘缓存上限与完整性检查：节流清理窗口内最多额外暂留 (< pruneEveryWrites) 个文件，
	// 显式 Prune() 收口后严格满足 <= maxImgFiles && <= maxImgBytes，且无 0 字节残余。
	prePruneFiles, _, preEmpty, merr := measureImageCache(dataDir)
	if merr != nil {
		t.Fatalf("统计 image_cache 失败: %v", merr)
	}
	if preEmpty != 0 {
		t.Fatalf("image_cache 不应存在 0 字节损坏残余文件, empty=%d", preEmpty)
	}
	if prePruneFiles > maxImgFiles+8 {
		t.Fatalf("image_cache 节流期内文件数异常偏高: files=%d (max=%d+8)", prePruneFiles, maxImgFiles)
	}
	if _, perr := imgCache.Prune(); perr != nil {
		t.Fatalf("收口 Prune image_cache 失败: %v", perr)
	}
	imgFiles, imgBytes, emptyFiles, merr := measureImageCache(dataDir)
	if merr != nil {
		t.Fatalf("统计 image_cache 失败: %v", merr)
	}
	if emptyFiles != 0 {
		t.Fatalf("image_cache 不应存在 0 字节损坏残余文件, empty=%d", emptyFiles)
	}
	if imgFiles > maxImgFiles || imgBytes > maxImgBytes {
		t.Fatalf("image_cache 超出受控上限: files=%d(<=%d) bytes=%d(<=%d)",
			imgFiles, maxImgFiles, imgBytes, maxImgBytes)
	}

	// 推进虚拟时钟越过全部 IdleTTL / TTL / MaxAge，验证内存与磁盘全面收敛
	clk.Advance(2 * time.Hour)
	memSvc.PurgeExpired(ctx)
	ctrlSvc.PurgeExpiredGroupConfigs()
	eventSvc.PurgeExpiredRateLimiters()

	if win.SessionCount() != 0 ||
		memSvc.ProfileCacheLen() != 0 ||
		memSvc.SummarySessionCount() != 0 ||
		ctrlSvc.GroupConfigCacheLen() != 0 ||
		eventSvc.RateLimiterLen() != 0 ||
		ctrlSvc.ActiveLockCount() != 0 {
		t.Fatalf("推进时钟清扫后内存缓存未完全归零: win=%d prof=%d sum=%d cfg=%d rl=%d lock=%d",
			win.SessionCount(), memSvc.ProfileCacheLen(), memSvc.SummarySessionCount(),
			ctrlSvc.GroupConfigCacheLen(), eventSvc.RateLimiterLen(), ctrlSvc.ActiveLockCount())
	}

	if _, perr := imgCache.Prune(); perr != nil {
		t.Fatalf("超时 Prune image_cache 失败: %v", perr)
	}
	if afterFiles, _, _, merr := measureImageCache(dataDir); merr != nil || afterFiles != 0 {
		t.Fatalf("推进时钟越过 MaxAge 后 image_cache 应清理归零, files=%d err=%v", afterFiles, merr)
	}

	// 再次访问已被淘汰归档的 g_compress_hot 与 g_sum_evict，验证回灌完整与 seq 单调递增
	reloadedHot := memSvc.GetSummaries(ctx, "g_compress_hot")
	if len(reloadedHot) != 1 || !reloadedHot[0].Fused {
		t.Fatalf("g_compress_hot 淘汰重加载后应保留二级融合屏障（不复活融合前旧摘要）, got=%+v", reloadedHot)
	}
	reloadedEvict := memSvc.GetSummaries(ctx, "g_sum_evict")
	if len(reloadedEvict) != 1 || reloadedEvict[0].Seq != prevSeq {
		t.Fatalf("g_sum_evict 淘汰重加载后应完整恢复 seq=%d, got=%+v", prevSeq, reloadedEvict)
	}
	for i := 0; i < memory.WindowCap; i++ {
		msg := entity.Message{
			MessageID:   fmt.Sprintf("evict-r1-m%d", i),
			GroupID:     "g_sum_evict",
			UserID:      "u_evict",
			MessageType: "group",
			Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: fmt.Sprintf("二次压缩消息 %d", i)}},
			Timestamp:   clk.Now().Unix() + int64(i),
		}
		full, perr := memSvc.PersistMessage(ctx, msg)
		if perr != nil {
			t.Fatalf("写入 g_sum_evict 二次消息失败: %v", perr)
		}
		if full && i == memory.WindowCap-1 {
			memSvc.Compress(ctx, msg)
		}
	}
	memSvc.WaitCompression()
	evictAfter := memSvc.GetSummaries(ctx, "g_sum_evict")
	if len(evictAfter) != 2 || evictAfter[1].Seq <= prevSeq {
		t.Fatalf("重加载后二次压缩的 seq 应严格单调递增 (>%d), got=%+v", prevSeq, evictAfter)
	}

	// 多波次循环 + GC 验证堆对象无持续线性泄漏
	var heapObjSamples []uint64
	for wave := 0; wave < 4; wave++ {
		for i := 0; i < 60; i++ {
			msg := entity.Message{
				MessageID:   fmt.Sprintf("wave-%d-%d", wave, i),
				GroupID:     fmt.Sprintf("g_wave_%d_%d", wave, i),
				UserID:      fmt.Sprintf("u_wave_%d", i),
				MessageType: "group",
				Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "多波次内存收敛验证消息"}},
				Timestamp:   clk.Now().Unix(),
			}
			_ = sendWithCtx(msg)
		}
		clk.Advance(2 * time.Hour)
		memSvc.PurgeExpired(ctx)
		ctrlSvc.PurgeExpiredGroupConfigs()
		eventSvc.PurgeExpiredRateLimiters()
		if win.SessionCount() != 0 || ctrlSvc.GroupConfigCacheLen() != 0 || eventSvc.RateLimiterLen() != 0 {
			t.Fatalf("第 %d 波清扫后缓存未归零", wave)
		}
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		heapObjSamples = append(heapObjSamples, ms.HeapObjects)
	}
	if len(heapObjSamples) >= 2 {
		first := heapObjSamples[0]
		last := heapObjSamples[len(heapObjSamples)-1]
		if last > first*2+25000 {
			t.Fatalf("多波次清理后堆对象数疑似异常增长: first=%d last=%d samples=%v", first, last, heapObjSamples)
		}
	}

	// 四大硬指标断言（三）：严格逆序关闭全部服务并断言 Goroutine 零泄漏
	cancel()
	if err := scheduler.Close(); err != nil {
		t.Fatalf("关闭 PluginScheduler 失败: %v", err)
	}
	closeMemoryService(memSvc)
	pluginSvc.Close()
	if err := store.Close(); err != nil {
		t.Fatalf("关闭 SQLite 失败: %v", err)
	}
	closedStore = true

	if curGoroutines, ok := waitGoroutineConverge(baseGoroutines, 3, 2*time.Second); !ok {
		t.Fatalf("压测全部关闭后 Goroutine 未回落至基线容差: baseline=%d current=%d", baseGoroutines, curGoroutines)
	}
}

// ---------------------------------------------------------------------------
// 3. 第二层：长稳浸泡压测（PLUMEBOT_SOAK_DURATION 环境变量门控）
// ---------------------------------------------------------------------------

func TestStabilitySoak(t *testing.T) {
	rawDuration := strings.TrimSpace(os.Getenv("PLUMEBOT_SOAK_DURATION"))
	if rawDuration == "" {
		t.Skip("set PLUMEBOT_SOAK_DURATION (e.g. 2h) to run soak test")
	}
	soakDur, err := time.ParseDuration(rawDuration)
	if err != nil || soakDur <= 0 {
		t.Fatalf("PLUMEBOT_SOAK_DURATION=%q 非法: %v", rawDuration, err)
	}

	logger.Init(logger.Config{Level: "error", Dir: t.TempDir()})
	defer func() { _ = logger.Close() }()

	baseGoroutines := runtime.NumGoroutine()
	dataDir := t.TempDir()
	store, err := sqlite.Open(dataDir)
	if err != nil {
		t.Fatalf("打开 SQLite 失败: %v", err)
	}
	closedStore := false
	defer func() {
		if !closedStore {
			_ = store.Close()
		}
	}()

	const (
		soakWinCap   = 64
		soakProfCap  = 48
		soakSumCap   = 32
		soakCfgCap   = 48
		soakRLCap    = 64
		soakImgFiles = 32
		soakImgBytes = int64(256 * 1024)
	)

	imgCache := imagecache.New(
		dataDir,
		imagecache.WithMaxAge(5*time.Minute),
		imagecache.WithMaxFiles(soakImgFiles),
		imagecache.WithMaxBytes(soakImgBytes),
		imagecache.WithPrunePolicy(2*time.Second, 16),
	)
	win := memory.NewWindow(memory.WithWindowBounds(5*time.Minute, soakWinCap))
	mockAgent := &countingAgent{}
	mockSum := &countingSummarizer{}
	mockDesc := newCachingMockDescriber(128, 30*time.Second, time.Now)
	mockSender := &countingSender{}

	memSvc := memory.NewMemoryServiceWithOptions(
		win,
		store,
		mockSum,
		memory.BuilderConfig{AgentName: "PlumeBot", DefaultPersona: "长稳压测人设"},
		mockDesc,
		memory.WithProfileBounds(5*time.Minute, soakProfCap),
		memory.WithSummaryBounds(5*time.Minute, soakSumCap),
	)
	ctrlSvc := control.NewControlService(
		config.ControlConfig{Mode: "auto"},
		store,
		control.WithGroupConfigCacheBounds(30*time.Second, soakCfgCap),
	)
	pluginSvc, _ := newEchoPluginService(t)
	eventSvc := event.NewEventService(
		agent.NewAgentService(mockAgent),
		memSvc,
		pluginSvc,
		ctrlSvc,
		config.MiddlewareConfig{
			RateLimit: config.RateLimitConfig{Rate: 2000, Burst: 500, MaxWaitSeconds: 1},
		},
		"999001",
		"PlumeBot",
		event.WithRateLimiterBounds(5*time.Minute, soakRLCap),
	)

	ctx, cancel := context.WithTimeout(context.Background(), soakDur)
	defer cancel()

	scheduler := event.NewPluginScheduler(
		store,
		pluginSvc,
		&mockSessionContextProvider{sender: mockSender},
		eventSvc,
		event.SchedulerOptions{PollInterval: 200 * time.Millisecond},
	)
	eventSvc.SetScheduler(scheduler)
	scheduler.Start(ctx)

	var wg sync.WaitGroup
	var totalMsgs atomic.Int64
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			var seq int
			for {
				select {
				case <-ctx.Done():
					return
				default:
				}
				seq++
				sid := (workerID*13 + seq) % 300
				gid := fmt.Sprintf("soak_g_%03d", sid)
				msg := entity.Message{
					MessageID:   fmt.Sprintf("soak-w%d-%d", workerID, seq),
					GroupID:     gid,
					UserID:      fmt.Sprintf("soak_u_%03d", sid%100),
					MessageType: "group",
					Mentioned:   seq%10 == 0,
					Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "长稳浸泡压测持续注入消息"}},
					Timestamp:   time.Now().Unix(),
				}
				if seq%15 == 0 {
					payload := make([]byte, 2048)
					copy(payload, fmt.Sprintf("soak-img-%d-%d", workerID, seq%40))
					if p, serr := imgCache.Save(payload); serr == nil {
						sum := md5.Sum(payload)
						msg.Parts = append(msg.Parts, entity.ContentPart{
							Type:     entity.PartTypeImage,
							URL:      p,
							FileHash: hex.EncodeToString(sum[:]),
						})
					}
				}
				_ = eventSvc.HandleMessage(domain.WithSender(ctx, mockSender), msg)
				totalMsgs.Add(1)
				time.Sleep(5 * time.Millisecond)
			}
		}(w)
	}

	sampleInterval := soakDur / 5
	if sampleInterval < 200*time.Millisecond {
		sampleInterval = 200 * time.Millisecond
	}
	if sampleInterval > 5*time.Minute {
		sampleInterval = 5 * time.Minute
	}
	ticker := time.NewTicker(sampleInterval)
	defer ticker.Stop()

	var heapObjSamples []uint64
	var heapInuseSamples []uint64
	sampleMem := func() {
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		heapObjSamples = append(heapObjSamples, ms.HeapObjects)
		heapInuseSamples = append(heapInuseSamples, ms.HeapInuse)
		f, b, empty, _ := measureImageCache(dataDir)
		if empty != 0 {
			t.Errorf("长稳浸泡期间检测到 0 字节损坏缓存文件: empty=%d", empty)
		}
		t.Logf("SOAK SAMPLE msgs=%d heap_inuse=%d heap_obj=%d goroutines=%d db_bytes=%d img_files=%d img_bytes=%d empty=%d agent=%d sum=%d",
			totalMsgs.Load(), ms.HeapInuse, ms.HeapObjects, runtime.NumGoroutine(),
			measureSQLiteFiles(dataDir), f, b, empty,
			mockAgent.calls.Load(), mockSum.calls.Load())
	}

loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-ticker.C:
			sampleMem()
		}
	}
	wg.Wait()
	sampleMem()

	if totalMsgs.Load() <= 0 {
		t.Fatal("长稳浸泡期间应至少处理 1 条消息")
	}
	if len(heapObjSamples) >= 2 {
		firstObj, lastObj := heapObjSamples[0], heapObjSamples[len(heapObjSamples)-1]
		firstInuse, lastInuse := heapInuseSamples[0], heapInuseSamples[len(heapInuseSamples)-1]
		if lastObj > firstObj*3+100000 || lastInuse > firstInuse*3+(64<<20) {
			t.Fatalf("长稳浸泡堆内存疑似失控增长: heapObj=%v heapInuse=%v", heapObjSamples, heapInuseSamples)
		}
	}

	// 校验有界不越界（收口 Prune 后严格不超容量/文件数上限）
	if _, perr := imgCache.Prune(); perr != nil {
		t.Fatalf("长稳浸泡收口 Prune 失败: %v", perr)
	}
	if win.SessionCount() > soakWinCap ||
		memSvc.ProfileCacheLen() > soakProfCap ||
		memSvc.SummarySessionCount() > soakSumCap ||
		ctrlSvc.GroupConfigCacheLen() > soakCfgCap ||
		eventSvc.RateLimiterLen() > soakRLCap {
		t.Fatalf("长稳浸泡运行态条目超限: win=%d prof=%d sum=%d cfg=%d rl=%d",
			win.SessionCount(), memSvc.ProfileCacheLen(), memSvc.SummarySessionCount(),
			ctrlSvc.GroupConfigCacheLen(), eventSvc.RateLimiterLen())
	}
	if f, b, empty, merr := measureImageCache(dataDir); merr != nil || empty != 0 || f > soakImgFiles || b > soakImgBytes {
		t.Fatalf("长稳浸泡磁盘缓存异常: files=%d bytes=%d empty=%d err=%v", f, b, empty, merr)
	}

	if err := scheduler.Close(); err != nil {
		t.Fatalf("关闭调度器失败: %v", err)
	}
	closeMemoryService(memSvc)
	pluginSvc.Close()
	if err := store.Close(); err != nil {
		t.Fatalf("关闭 SQLite 失败: %v", err)
	}
	closedStore = true

	if curGoroutines, ok := waitGoroutineConverge(baseGoroutines, 3, 2*time.Second); !ok {
		t.Fatalf("长稳浸泡关闭后 Goroutine 未回落: baseline=%d current=%d", baseGoroutines, curGoroutines)
	}
}
