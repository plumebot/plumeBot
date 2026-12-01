package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// Sender 封装事件级回复发送能力。
type Sender interface {
	Send(ctx context.Context, r entity.Reply) error
}

type senderCtxKey struct{}

func WithSender(ctx context.Context, s Sender) context.Context {
	return context.WithValue(ctx, senderCtxKey{}, s)
}

func SenderFrom(ctx context.Context) (Sender, bool) {
	s, ok := ctx.Value(senderCtxKey{}).(Sender)
	return s, ok
}

// SessionContextProvider 为无入站事件的主动场景构造带发送器与群管能力的会话上下文。
type SessionContextProvider interface {
	SessionContext(ctx context.Context, session entity.Session) context.Context
}
