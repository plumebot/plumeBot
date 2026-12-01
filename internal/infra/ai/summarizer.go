package ai

import (
	"context"
	"fmt"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"go.uber.org/zap"

	"plumebot/internal/domain"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
)

// EinoSummarizer 使用原始 ChatModel 执行单次摘要推理。
type EinoSummarizer struct {
	cm    model.BaseChatModel
	model string
}

// NewSummarizer 根据对话模型条目构建摘要器。
func NewSummarizer(ctx context.Context, cfg config.Config) (domain.Summarizer, error) {
	entry, err := chatEntry(cfg)
	if err != nil {
		return nil, err
	}
	cm, err := buildModelFromEntry(ctx, entry, cfg.LLM.TimeoutSeconds)
	if err != nil {
		return nil, err
	}
	return &EinoSummarizer{cm: cm, model: entry.Model}, nil
}

// Summarize 执行单次摘要推理并返回输出文本。
func (s *EinoSummarizer) Summarize(ctx context.Context, system, user string) (string, error) {
	l := logger.From(ctx)
	start := time.Now()
	msg, err := s.cm.Generate(ctx, []*schema.Message{
		schema.SystemMessage(system),
		schema.UserMessage(user),
	})
	fields := []zap.Field{
		logger.S("model", s.model),
		logger.I64("latency_ms", time.Since(start).Milliseconds()),
	}
	if err != nil {
		fields = append(fields, logger.Err(err))
		l.Warn("模型调用失败", fields...)
		return "", fmt.Errorf("摘要推理失败: %w", err)
	}
	if msg.ResponseMeta != nil && msg.ResponseMeta.Usage != nil {
		u := msg.ResponseMeta.Usage
		fields = append(fields,
			logger.I("prompt_tokens", u.PromptTokens),
			logger.I("completion_tokens", u.CompletionTokens),
			logger.I("total_tokens", u.TotalTokens))
	}
	l.Info("模型调用", fields...)
	return msg.Content, nil
}
