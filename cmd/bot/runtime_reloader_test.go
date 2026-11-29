package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/ai"
	"plumebot/internal/infra/sqlite"
	"plumebot/internal/service/memory"
	"plumebot/pkg/config"
)

type fakeRuntimeAgent struct {
	name string
}

func (a *fakeRuntimeAgent) Generate(_ context.Context, _ []entity.ChatMessage) (string, error) {
	return a.name, nil
}

type fakeRuntimeSummarizer struct {
	model string
}

func (s *fakeRuntimeSummarizer) Summarize(_ context.Context, _, _ string) (string, error) {
	return s.model, nil
}

type fakeRuntimeDescriber struct {
	id string
}

func (d *fakeRuntimeDescriber) Describe(_ context.Context, _ entity.ContentPart) (string, error) {
	return d.id, nil
}

func TestRuntimeReloaderSwapsPreservesVisionCacheAndProtectsOnFailure(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.CreateLLMModel(ctx, entity.LLMModel{
		Name: "chat-a", Provider: "openai", BaseURL: "https://api.example.com/v1", APIKey: "sk-chat-a", Model: "model-a",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateLLMModel(ctx, entity.LLMModel{
		Name: "chat-b", Provider: "openai", BaseURL: "https://api.example.com/v1", APIKey: "sk-chat-b", Model: "model-b",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateLLMModel(ctx, entity.LLMModel{
		Name: "vision-a", Provider: "openai", BaseURL: "https://api.example.com/v1", APIKey: "sk-vision-a", Model: "vl-a",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateLLMModel(ctx, entity.LLMModel{
		Name: "vision-b", Provider: "openai", BaseURL: "https://api.example.com/v1", APIKey: "sk-vision-b", Model: "vl-b",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertLLMSettings(ctx, entity.LLMSettings{
		TimeoutSeconds: 45, RecallMinSimilarity: 0.45,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAgent(ctx, entity.AgentProfile{
		Name:         "Alpha",
		SystemPrompt: "Alpha 人设",
		IsActive:     true,
		Platform:     entity.PlatformOneBot,
		ChatModel:    "chat-a",
		VisionModel:  "vision-a",
		Prompt:       entity.AgentPromptConfig{FactsPerMember: 2, JargonCap: 5},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAgent(ctx, entity.AgentProfile{
		Name:         "Beta",
		SystemPrompt: "Beta 人设",
		IsActive:     false,
		Platform:     entity.PlatformOneBot,
		ChatModel:    "chat-b",
		VisionModel:  "vision-a",
		Prompt:       entity.AgentPromptConfig{FactsPerMember: 6, JargonCap: 15},
	}); err != nil {
		t.Fatal(err)
	}

	var failAgent atomic.Bool
	var failSummarizer atomic.Bool
	var failDescriber atomic.Bool
	var describerBuilds atomic.Int32

	reg := ai.NewRegistry()
	if err := reg.Register(config.DefaultLLMProvider, func(_ context.Context, cfg config.Config) (domain.Agent, error) {
		if failAgent.Load() {
			return nil, errors.New("agent build failed")
		}
		entry, _ := cfg.LLM.ChatEntry()
		return &fakeRuntimeAgent{name: cfg.Agent.Name + ":" + entry.Model}, nil
	}); err != nil {
		t.Fatal(err)
	}

	initAgent := &fakeRuntimeAgent{name: "Alpha:model-a"}
	initSum := &fakeRuntimeSummarizer{model: "model-a"}
	initDesc := &fakeRuntimeDescriber{id: "desc-initial"}

	agentProxy := newSwappableAgent(initAgent)
	sumProxy := newSwappableSummarizer(initSum)
	memSvc := memory.NewMemoryService(
		memory.NewWindow(),
		store,
		sumProxy,
		memory.BuilderConfig{AgentName: "Alpha", Prompt: config.PromptConfig{FactsPerMember: 2}},
		initDesc,
	)

	models, _ := store.ListLLMModels(ctx)
	settings, _ := store.GetLLMSettings(ctx)
	active, _ := store.GetActiveAgent(ctx)
	_, baseModelCfg := applyRuntimeLLMAndAgent(config.Config{}, models, *settings, *active, func(string) string { return "" })

	reloader := newAgentRuntimeReloader(
		config.Config{},
		store,
		reg,
		agentProxy,
		sumProxy,
		memSvc,
		nil,
		initDesc,
		visionModelFingerprint(baseModelCfg),
		reloaderOptions{
			envLookup: func(string) string { return "" },
			newSummarizer: func(_ context.Context, cfg config.Config) (domain.Summarizer, error) {
				if failSummarizer.Load() {
					return nil, errors.New("summarizer build failed")
				}
				entry, _ := cfg.LLM.ChatEntry()
				return &fakeRuntimeSummarizer{model: entry.Model}, nil
			},
			newDescriber: func(_ context.Context, cfg config.Config) (domain.MediaDescriber, error) {
				if failDescriber.Load() {
					return nil, errors.New("describer build failed")
				}
				n := describerBuilds.Add(1)
				entry, _ := cfg.LLM.VisionEntry()
				return &fakeRuntimeDescriber{id: entry.Model + "#" + string(rune('0'+n))}, nil
			},
		},
	)

	// 1. 切换到同平台且共用同一 vision-a 的 Beta：应热替换 Agent/Summarizer/Persona，同时复用 initDesc 实例保留描述缓存！
	if _, err := store.ActivateAgent(ctx, "Beta"); err != nil {
		t.Fatal(err)
	}
	if err := reloader.ReloadActiveAgent(ctx); err != nil {
		t.Fatalf("ReloadActiveAgent(Beta) 失败: %v", err)
	}
	if got, _ := agentProxy.Generate(ctx, nil); got != "Beta:model-b" {
		t.Fatalf("热切换后 Agent 回复不符: %q", got)
	}
	if got, _ := sumProxy.Summarize(ctx, "", ""); got != "model-b" {
		t.Fatalf("热切换后 Summarizer 模型不符: %q", got)
	}
	if describerBuilds.Load() != 0 || reloader.describer != initDesc {
		t.Fatalf("视觉模型未变化时应复用原 describer 保留描述缓存, builds=%d", describerBuilds.Load())
	}
	msgs, err := memSvc.BuildMessages(ctx, entity.Message{
		MessageID: "m1", GroupID: "g1", UserID: "u1", MessageType: "group",
		Parts: []entity.ContentPart{{Type: entity.PartTypeImage, URL: "https://example.com/1.png"}},
	}, "bot")
	if err != nil || !strings.Contains(msgs[0].Parts[0].Text, "Beta 人设") || !strings.Contains(msgs[len(msgs)-1].Parts[0].Text, "desc-initial") {
		t.Fatalf("Beta 组装结果或缓存 describer 不符: %+v err=%v", msgs, err)
	}

	// 2. 先验构造失败保护：newSummarizer 报错时，线上 Agent/Summarizer/Describer 均保持原样不受污染。
	failSummarizer.Store(true)
	if err := reloader.ReloadActiveAgent(ctx); err == nil {
		t.Fatal("Summarizer 构造失败时 ReloadActiveAgent 应返回错误")
	}
	failSummarizer.Store(false)
	if got, _ := agentProxy.Generate(ctx, nil); got != "Beta:model-b" {
		t.Fatalf("失败后线上 Agent 不应被污染, 实际: %q", got)
	}

	// 3. 切换视觉模型为 vision-b：应重建 describer；若清空 vision_model，应关闭描述（置 nil）。
	beta, _ := store.GetAgent(ctx, "Beta")
	beta.VisionModel = "vision-b"
	if _, err := store.UpdateAgent(ctx, *beta); err != nil {
		t.Fatal(err)
	}
	if err := reloader.ReloadActiveAgent(ctx); err != nil {
		t.Fatalf("切换 vision-b 失败: %v", err)
	}
	if describerBuilds.Load() != 1 {
		t.Fatalf("更换视觉模型应重建 describer, 实际 builds=%d", describerBuilds.Load())
	}

	failDescriber.Store(true)
	beta.VisionModel = "vision-a"
	if _, err := store.UpdateAgent(ctx, *beta); err != nil {
		t.Fatal(err)
	}
	if err := reloader.ReloadActiveAgent(ctx); err == nil {
		t.Fatal("Describer 构造失败应拦截")
	}
	failDescriber.Store(false)

	beta.VisionModel = ""
	if _, err := store.UpdateAgent(ctx, *beta); err != nil {
		t.Fatal(err)
	}
	if err := reloader.ReloadActiveAgent(ctx); err != nil {
		t.Fatalf("清空视觉模型失败: %v", err)
	}
	if reloader.describer != nil {
		t.Fatalf("清空视觉模型后 describer 应为 nil, 实际: %#v", reloader.describer)
	}
}

func TestRuntimeReloaderConcurrentRace(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.CreateLLMModel(ctx, entity.LLMModel{Name: "chat", Provider: "openai", Model: "m1"}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAgent(ctx, entity.AgentProfile{
		Name: "Alpha", SystemPrompt: "人设", IsActive: true, Platform: entity.PlatformOneBot, ChatModel: "chat",
	}); err != nil {
		t.Fatal(err)
	}

	reg := ai.NewRegistry()
	_ = reg.Register(config.DefaultLLMProvider, func(_ context.Context, cfg config.Config) (domain.Agent, error) {
		return &fakeRuntimeAgent{name: cfg.Agent.Name}, nil
	})
	agentProxy := newSwappableAgent(&fakeRuntimeAgent{name: "Alpha"})
	sumProxy := newSwappableSummarizer(&fakeRuntimeSummarizer{model: "m1"})
	memSvc := memory.NewMemoryService(memory.NewWindow(), store, sumProxy, memory.BuilderConfig{AgentName: "Alpha"})
	reloader := newAgentRuntimeReloader(
		config.Config{},
		store,
		reg,
		agentProxy,
		sumProxy,
		memSvc,
		nil,
		nil,
		"",
		reloaderOptions{
			envLookup: func(string) string { return "" },
			newSummarizer: func(_ context.Context, _ config.Config) (domain.Summarizer, error) {
				return &fakeRuntimeSummarizer{model: "m1"}, nil
			},
		},
	)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if err := reloader.ReloadActiveAgent(ctx); err != nil {
					t.Errorf("并发 ReloadActiveAgent 失败: %v", err)
				}
			}
		}()
	}
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				if _, err := agentProxy.Generate(ctx, nil); err != nil {
					t.Errorf("并发 Generate 失败: %v", err)
				}
				if _, err := sumProxy.Summarize(ctx, "", ""); err != nil {
					t.Errorf("并发 Summarize 失败: %v", err)
				}
			}
		}()
	}
	wg.Wait()
}
