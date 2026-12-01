package admin

import (
	"context"

	"plumebot/internal/domain/entity"
)

func (s *Service) ListPersonas(ctx context.Context) ([]entity.Persona, error) {
	return s.store.ListPersonas(ctx)
}

func (s *Service) GetPersonaByAgent(ctx context.Context, agent string) (*entity.Persona, error) {
	return s.store.GetPersonaByAgent(ctx, agent)
}

// UpsertPersona 校验并保存指定 agent 的人格模板。
func (s *Service) UpsertPersona(ctx context.Context, by string, p entity.Persona) (*entity.Persona, error) {
	if err := validatePersona(&p); err != nil {
		return nil, err
	}
	if err := s.store.UpsertPersona(ctx, p); err != nil {
		return nil, err
	}
	s.audit(ctx, by, "persona", p.Agent)
	return &p, nil
}