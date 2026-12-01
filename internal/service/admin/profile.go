package admin

import (
	"context"

	"plumebot/internal/domain/entity"
)

func (s *Service) GetGroupProfile(ctx context.Context, groupID string) (*entity.GroupProfile, error) {
	return s.store.GetGroupProfile(ctx, groupID)
}

// UpsertGroupProfile 保存群画像并失效内存缓存。
func (s *Service) UpsertGroupProfile(ctx context.Context, by string, p entity.GroupProfile) (*entity.GroupProfile, error) {
	if err := validateGroupProfile(&p); err != nil {
		return nil, err
	}
	if err := s.store.UpsertGroupProfile(ctx, p); err != nil {
		return nil, err
	}
	s.mem.InvalidateGroupProfile(p.GroupID)
	s.audit(ctx, by, "group_profile", p.GroupID)
	return &p, nil
}

// DeleteGroupProfile 删除群画像并失效内存缓存。
func (s *Service) DeleteGroupProfile(ctx context.Context, by, groupID string) error {
	if err := s.store.DeleteGroupProfile(ctx, groupID); err != nil {
		return err
	}
	s.mem.InvalidateGroupProfile(groupID)
	s.audit(ctx, by, "group_profile", groupID)
	return nil
}