package admin

import (
	"context"

	"plumebot/internal/domain/entity"
)

func (s *Service) ListGroupConfigs(ctx context.Context) ([]entity.GroupConfig, error) {
	return s.store.ListGroupConfigs(ctx)
}

func (s *Service) GetGroupConfig(ctx context.Context, groupID string) (*entity.GroupConfig, error) {
	return s.store.GetGroupConfig(ctx, groupID)
}

// UpsertGroupConfig 校验并保存单群配置，同时失效缓存。
func (s *Service) UpsertGroupConfig(ctx context.Context, by string, cfg entity.GroupConfig) (*entity.GroupConfig, error) {
	if err := validateGroupConfig(&cfg); err != nil {
		return nil, err
	}
	if err := s.store.UpsertGroupConfig(ctx, cfg); err != nil {
		return nil, err
	}
	if s.groupCfgInv != nil {
		s.groupCfgInv.InvalidateGroupConfig(cfg.GroupID)
	}
	s.audit(ctx, by, "group_config", cfg.GroupID)
	return &cfg, nil
}

// DeleteGroupConfig 删除单群配置并失效缓存。
func (s *Service) DeleteGroupConfig(ctx context.Context, by, groupID string) error {
	if err := s.store.DeleteGroupConfig(ctx, groupID); err != nil {
		return err
	}
	if s.groupCfgInv != nil {
		s.groupCfgInv.InvalidateGroupConfig(groupID)
	}
	s.audit(ctx, by, "group_config", groupID)
	return nil
}