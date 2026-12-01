package ai

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
	"go.uber.org/zap"

	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/ai/toolmiddleware"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
)

const defaultMaxIterations = 20

var errNoModelOutput = errors.New("模型未返回任何消息")

// EinoAgent 基于 eino ChatModelAgent 执行对话推理。
type EinoAgent struct {
	agent        *adk.ChatModelAgent
	model        string
	outputLimits toolmiddleware.ToolOutputLimitConfig
}

// NewEinoAgent 组装 ChatModelAgent，按需挂载工具与输出限流中间件。
func NewEinoAgent(ctx context.Context, cm model.BaseChatModel, tools []tool.BaseTool, acfg config.AgentConfig, outputLimits ...toolmiddleware.ToolOutputLimitConfig) (*EinoAgent, error) {
	limits := toolmiddleware.ToolOutputLimitConfig{}
	if len(outputLimits) > 0 {
		limits = outputLimits[0]
	}
	cfg := &adk.ChatModelAgentConfig{
		Name:          acfg.Name,
		Description:   acfg.Description,
		Instruction:   acfg.SystemPrompt,
		Model:         cm,
		MaxIterations: defaultMaxIterations,
	}
	if len(tools) > 0 {
		cfg.ToolsConfig = adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{
				Tools: tools,
				ToolCallMiddlewares: []compose.ToolMiddleware{
					toolmiddleware.NewToolCallLogger(),
					toolmiddleware.NewToolOutputLimiter(limits),
				},
				UnknownToolsHandler: toolmiddleware.HandleUnknownTool,
			},
		}
	}

	agent, err := adk.NewChatModelAgent(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("组装 ChatModelAgent 失败: %w", err)
	}
	return &EinoAgent{agent: agent, outputLimits: limits}, nil
}

// Generate 转换业务消息并执行推理，返回最终文本回复。
func (e *EinoAgent) Generate(ctx context.Context, msgs []entity.ChatMessage) (string, error) {
	l := logger.From(ctx)
	start := time.Now()

	schemaMsgs, err := ToSchema(msgs)
	if err != nil {
		l.Warn("模型调用失败",
			logger.S("model", e.model),
			logger.I64("latency_ms", time.Since(start).Milliseconds()), logger.Err(err))
		return "", err
	}

	runCtx := toolmiddleware.WithToolOutputBudget(ctx, e.outputLimits)
	iter := e.agent.Run(runCtx, &adk.AgentInput{Messages: schemaMsgs, EnableStreaming: false})

	var last *schema.Message
	for {
		ev, ok := iter.Next()
		if !ok {
			break
		}
		if ev.Err != nil {
			l.Warn("模型调用失败",
				logger.S("model", e.model),
				logger.I64("latency_ms", time.Since(start).Milliseconds()), logger.Err(ev.Err))
			return "", ev.Err
		}
		if ev.Output != nil && ev.Output.MessageOutput != nil && !ev.Output.MessageOutput.IsStreaming {
			last = ev.Output.MessageOutput.Message
		}
	}
	if last == nil {
		l.Warn("模型调用失败",
			logger.S("model", e.model),
			logger.I64("latency_ms", time.Since(start).Milliseconds()), logger.Err(errNoModelOutput))
		return "", errNoModelOutput
	}
	fields := []zap.Field{
		logger.S("model", e.model),
		logger.I64("latency_ms", time.Since(start).Milliseconds()),
	}
	if last.ResponseMeta != nil && last.ResponseMeta.Usage != nil {
		u := last.ResponseMeta.Usage
		fields = append(fields,
			logger.I("prompt_tokens", u.PromptTokens),
			logger.I("completion_tokens", u.CompletionTokens),
			logger.I("total_tokens", u.TotalTokens))
	}
	l.Info("模型调用", fields...)
	return FromSchema(last), nil
}
