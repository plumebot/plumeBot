package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// Control 判断是否回复当前消息并在回复后更新状态规则。
type Control interface {
	ShouldReply(ctx context.Context, msg entity.Message) (entity.Decision, error)
	OnReplied(ctx context.Context, msg entity.Message) error
}
