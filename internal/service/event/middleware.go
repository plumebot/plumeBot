package event

import (
	"context"
	"crypto/rand"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

// Handler 定义入站消息处理函数签名。
type Handler func(ctx context.Context, msg entity.Message) error

// Middleware 定义入站消息中间件。
type Middleware func(next Handler) Handler

func chain(mws []Middleware, final Handler) Handler {
	h := final
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

func logMiddleware(next Handler) Handler {
	return func(ctx context.Context, msg entity.Message) error {
		ctx = logger.WithLogger(ctx, logger.From(ctx).With(logger.S("turn_id", rand.Text())))
		logger.From(ctx).Info("收到消息",
			logger.S("message_id", msg.MessageID),
			logger.S("group_id", msg.GroupID),
			logger.S("user_id", msg.UserID),
			logger.S("message_type", msg.MessageType),
			logger.B("mentioned", msg.Mentioned),
			logger.S("content", msg.Render()),
		)
		return next(ctx, msg)
	}
}
