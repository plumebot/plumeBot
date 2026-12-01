package entity

import (
	"context"

	sdkentity "github.com/plumebot/plumebot-sdk/plugin"
)

// Session 表示一次推理或插件调用的会话身份，透传自 plumebot-sdk。
type Session = sdkentity.Session

type sessionCtxKey struct{}

func WithSession(ctx context.Context, s Session) context.Context {
	return context.WithValue(ctx, sessionCtxKey{}, s)
}

func SessionFrom(ctx context.Context) (Session, bool) {
	s, ok := ctx.Value(sessionCtxKey{}).(Session)
	return s, ok
}
