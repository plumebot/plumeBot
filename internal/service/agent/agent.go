package agent

import (
	"context"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
)

// AgentService 封装 Agent 推理调用。
type AgentService struct {
	agent domain.Agent
}

func NewAgentService(agent domain.Agent) *AgentService {
	return &AgentService{agent: agent}
}

func (s *AgentService) GenerateReply(ctx context.Context, msgs []entity.ChatMessage) (string, error) {
	return s.agent.Generate(ctx, msgs)
}
