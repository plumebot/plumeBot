package ai

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/components/model"

	"plumebot/internal/domain"
	"plumebot/internal/infra/ai/toolmiddleware"
	"plumebot/pkg/config"
)

// Factory 根据配置构建 domain.Agent。
type Factory func(ctx context.Context, cfg config.Config) (domain.Agent, error)

// Registry 管理各 LLM provider 的构建工厂。
type Registry struct {
	factories map[string]Factory
}

func NewRegistry() *Registry {
	return &Registry{factories: make(map[string]Factory)}
}

// Register 注册 provider 工厂，重名时返回错误。
func (r *Registry) Register(name string, f Factory) error {
	if _, ok := r.factories[name]; ok {
		return fmt.Errorf("provider %q 已注册", name)
	}
	r.factories[name] = f
	return nil
}

// NewAgent 按对话模型条目对应的 provider 构建 Agent。
func (r *Registry) NewAgent(ctx context.Context, cfg config.Config) (domain.Agent, error) {
	entry, err := chatEntry(cfg)
	if err != nil {
		return nil, err
	}
	name := entry.Provider
	if name == "" {
		name = config.DefaultLLMProvider
	}

	f, ok := r.factories[name]
	if !ok {
		return nil, fmt.Errorf("未知 LLM provider %q（已注册：%s）", name, registeredProviders(r.factories))
	}
	return f(ctx, cfg)
}

func registeredProviders(m map[string]Factory) string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// NewOpenAIFactory 创建 OpenAI 兼容接口的 Agent 构建工厂。
func NewOpenAIFactory(tr *ToolsRegistry) Factory {
	return func(ctx context.Context, cfg config.Config) (domain.Agent, error) {
		entry, err := chatEntry(cfg)
		if err != nil {
			return nil, err
		}
		cm, err := buildModelFromEntry(ctx, entry, cfg.LLM.TimeoutSeconds)
		if err != nil {
			return nil, err
		}

		tools, err := tr.EnabledTools(cfg.Tools.Enabled)
		if err != nil {
			return nil, err
		}
		acfg := cfg.Agent
		if acfg.Name == "" {
			acfg.Name = config.DefaultAgentName
		}
		if acfg.Description == "" {
			acfg.Description = config.DefaultAgentDescription
		}
		agt, err := NewEinoAgent(ctx, cm, tools, acfg, toolmiddleware.ToolOutputLimitConfig{PerCallChars: cfg.Tools.MaxOutputChars, TotalChars: cfg.Tools.MaxTotalOutputChars})
		if err != nil {
			return nil, err
		}
		agt.model = entry.Model
		return agt, nil
	}
}

func chatEntry(cfg config.Config) (config.LLMModelConfig, error) {
	entry, ok := cfg.LLM.ChatEntry()
	if !ok {
		return config.LLMModelConfig{}, errors.New("llm.chat_model 未指向任何 models 条目（需至少配置一个模型条目）")
	}
	return entry, nil
}

func buildModelFromEntry(ctx context.Context, e config.LLMModelConfig, timeoutSeconds int) (model.BaseChatModel, error) {
	baseURL := e.BaseURL
	if baseURL == "" {
		baseURL = config.DefaultOpenAIBaseURL
	}
	if e.Model == "" {
		return nil, fmt.Errorf("llm.models[%s].model 未配置（空值不可猜测，请在 config.yaml 中填写模型名）", e.Name)
	}
	timeout := timeoutSeconds
	if timeout <= 0 {
		timeout = config.DefaultLLMTimeoutSeconds
	}

	var temperature *float32
	if e.Temperature != nil {
		t := float32(*e.Temperature)
		temperature = &t
	}
	var maxTokens *int
	if e.MaxTokens > 0 {
		mt := e.MaxTokens
		maxTokens = &mt
	}

	cm, err := openai.NewChatModel(ctx, &openai.ChatModelConfig{
		BaseURL:             baseURL,
		APIKey:              e.APIKey,
		Model:               e.Model,
		Timeout:             time.Duration(timeout) * time.Second,
		Temperature:         temperature,
		MaxCompletionTokens: maxTokens,
		ReasoningEffort:     openai.ReasoningEffortLevelLow,
	})
	if err != nil {
		return nil, fmt.Errorf("构造 openai ChatModel 失败: %w", err)
	}
	return cm, nil
}
