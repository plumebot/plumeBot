package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// LogReader 读取结构化日志文件并计算查询内容指纹。
type LogReader interface {
	Query(ctx context.Context, q entity.LogQuery) (entity.LogPage, error)
	Fingerprint(ctx context.Context, q entity.LogQuery) (string, error)
}
