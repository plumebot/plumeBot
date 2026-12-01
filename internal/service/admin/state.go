package admin

import (
	"context"

	"plumebot/internal/domain/entity"
)

func (s *Service) GetBotState(ctx context.Context, sessionKey string) (*entity.BotState, error) {
	return s.store.GetBotState(ctx, sessionKey)
}