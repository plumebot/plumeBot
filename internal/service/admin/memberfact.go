package admin

import (
	"context"
	"slices"
	"strings"

	"plumebot/internal/domain/entity"
)

func (s *Service) ListMemberFacts(ctx context.Context, groupID, userID string) ([]string, error) {
	return s.store.ListMemberFacts(ctx, groupID, userID)
}

// AddMemberFact 添加一条成员事实。
func (s *Service) AddMemberFact(ctx context.Context, by, groupID, userID, fact string) error {
	if err := validateMemberFact(userID, fact); err != nil {
		return err
	}
	fact = strings.TrimSpace(fact)
	if err := s.store.AddMemberFact(ctx, groupID, userID, fact); err != nil {
		return err
	}
	s.audit(ctx, by, "member_facts", groupID+"/"+userID+"/"+fact)
	return nil
}

// DeleteMemberFact 删除指定成员事实，不存在时返回 entity.ErrNotFound。
func (s *Service) DeleteMemberFact(ctx context.Context, by, groupID, userID, fact string) error {
	items, err := s.store.ListMemberFacts(ctx, groupID, userID)
	if err != nil {
		return err
	}
	if !slices.Contains(items, fact) {
		return entity.ErrNotFound
	}
	if err := s.store.DeleteMemberFact(ctx, groupID, userID, fact); err != nil {
		return err
	}
	s.audit(ctx, by, "member_facts", groupID+"/"+userID+"/"+fact)
	return nil
}