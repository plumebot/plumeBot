package logsvc

import (
	"context"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
)

const (
	defaultLimit = 200
	maxLimit     = 1000
)

// Service 提供带参数归一化的日志查询服务。
type Service struct {
	reader domain.LogReader
}

func New(reader domain.LogReader) *Service {
	return &Service{reader: reader}
}

// Query 归一化分页参数后查询日志。
func (s *Service) Query(ctx context.Context, q entity.LogQuery) (entity.LogPage, error) {
	return s.reader.Query(ctx, normalizeQuery(q))
}

// Fingerprint 归一化查询参数后计算日志指纹。
func (s *Service) Fingerprint(ctx context.Context, q entity.LogQuery) (string, error) {
	return s.reader.Fingerprint(ctx, normalizeQuery(q))
}

func normalizeQuery(q entity.LogQuery) entity.LogQuery {
	if q.Limit <= 0 {
		q.Limit = defaultLimit
	}
	if q.Limit > maxLimit {
		q.Limit = maxLimit
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	return q
}
