package admin

import (
	"context"
	"errors"

	"plumebot/internal/domain/entity"
)

// ListJargonWithStatus 列出群黑话，支持按状态过滤。
func (s *Service) ListJargonWithStatus(ctx context.Context, groupID, status string) ([]entity.Jargon, error) {
	items, err := s.store.ListJargonWithStatus(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if status == "" || status == "all" {
		return items, nil
	}
	out := items[:0]
	for _, it := range items {
		if it.Status == status {
			out = append(out, it)
		}
	}
	return out, nil
}

// AddJargon 添加群黑话并直接置为 confirmed 状态。
func (s *Service) AddJargon(ctx context.Context, by, groupID, jargon string) (*entity.Jargon, error) {
	if err := validateJargon(jargon); err != nil {
		return nil, err
	}
	items, err := s.store.ListJargonWithStatus(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if len(items) >= maxJargonPerGroup {
		return nil, entity.ValidationErrorf("该群黑话已达上限 %d 条", maxJargonPerGroup)
	}
	if err := s.store.AddJargon(ctx, groupID, jargon); err != nil {
		return nil, err
	}
	// 已是 confirmed 时重复确认会返回 ErrNotFound，视为成功
	if err := s.store.ConfirmJargon(ctx, groupID, jargon); err != nil && !errors.Is(err, entity.ErrNotFound) {
		return nil, err
	}
	s.audit(ctx, by, "group_jargon", groupID+"/"+jargon)
	return &entity.Jargon{GroupID: groupID, Jargon: jargon, Status: "confirmed"}, nil
}

// DeleteJargon 删除指定群黑话，不存在时返回 entity.ErrNotFound。
func (s *Service) DeleteJargon(ctx context.Context, by, groupID, jargon string) error {
	items, err := s.store.ListJargonWithStatus(ctx, groupID)
	if err != nil {
		return err
	}
	if !containsJargon(items, jargon) {
		return entity.ErrNotFound
	}
	if err := s.store.DeleteJargon(ctx, groupID, jargon); err != nil {
		return err
	}
	s.audit(ctx, by, "group_jargon", groupID+"/"+jargon)
	return nil
}

// ConfirmJargon 审核通过指定群黑话。
func (s *Service) ConfirmJargon(ctx context.Context, by, groupID, jargon string) (*entity.Jargon, error) {
	if err := s.store.ConfirmJargon(ctx, groupID, jargon); err != nil {
		return nil, err
	}
	s.audit(ctx, by, "group_jargon", groupID+"/"+jargon)
	return &entity.Jargon{GroupID: groupID, Jargon: jargon, Status: "confirmed"}, nil
}

func containsJargon(items []entity.Jargon, jargon string) bool {
	for _, it := range items {
		if it.Jargon == jargon {
			return true
		}
	}
	return false
}