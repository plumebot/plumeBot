package domain

import "context"

// DirectorySyncer 抽象向当前 IM 平台实时拉取群名、私聊用户昵称与群成员名片/昵称的能力。
type DirectorySyncer interface {
	SyncGroupName(ctx context.Context, groupID string) (string, error)
	SyncPrivateName(ctx context.Context, userID string) (string, error)
	SyncMemberName(ctx context.Context, groupID, userID string) (string, error)
}
