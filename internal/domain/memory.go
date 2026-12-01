package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// Memory 管理短期上下文窗口的写入、读取与批次清理。
type Memory interface {
	// AppendToSession 追加消息到指定会话窗口，返回窗口是否已满。
	AppendToSession(ctx context.Context, sessionID string, msg entity.Message) (full bool, err error)
	GetWindow(ctx context.Context, sessionID string) ([]entity.Message, error)
	RemoveByIDs(ctx context.Context, sessionID string, ids []string) (int, error)
	ListSessions() ([]string, error)
}
