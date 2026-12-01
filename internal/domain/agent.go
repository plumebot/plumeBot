package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// Agent 接收完整消息列表并返回文本回复。
type Agent interface {
	Generate(ctx context.Context, messages []entity.ChatMessage) (string, error)
}
