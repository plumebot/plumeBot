package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// GroupManager 执行事件级群管理动作。
type GroupManager interface {
	Execute(ctx context.Context, action entity.GroupAction) error
}

type groupManagerCtxKey struct{}

// WithGroupManager 将事件级 GroupManager 注入 context。
func WithGroupManager(ctx context.Context, gm GroupManager) context.Context {
	return context.WithValue(ctx, groupManagerCtxKey{}, gm)
}

// GroupManagerFrom 从 context 取出 GroupManager。
func GroupManagerFrom(ctx context.Context) (GroupManager, bool) {
	gm, ok := ctx.Value(groupManagerCtxKey{}).(GroupManager)
	return gm, ok
}
