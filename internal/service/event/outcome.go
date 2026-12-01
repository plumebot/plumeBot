package event

import (
	"context"
	"sync"

	"go.uber.org/zap"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

// Outcome 表示入站消息的处理结局。
type Outcome string

const (
	OutcomeAgentReplied    Outcome = "agent_replied"
	OutcomeCommand         Outcome = "command"
	OutcomeCommandNotFound Outcome = "command_not_found"
	OutcomeNotTriggered    Outcome = "not_triggered"
	OutcomeEmptyReply      Outcome = "empty_reply"
	OutcomeRateLimited     Outcome = "rate_limited"
	OutcomeSensitive       Outcome = "sensitive"
	OutcomeControlError    Outcome = "control_error"
	OutcomePromptFail      Outcome = "prompt_fail"
	OutcomeAgentFail       Outcome = "agent_fail"
	OutcomeSendFail        Outcome = "send_fail"
	OutcomeNoSender        Outcome = "no_sender"
	OutcomeCommandError    Outcome = "command_error"
)

func isWarnOutcome(oc Outcome) bool {
	switch oc {
	case OutcomeAgentReplied, OutcomeCommand, OutcomeCommandNotFound,
		OutcomeNotTriggered, OutcomeEmptyReply:
		return false
	default:
		return true
	}
}

type recallCallStats struct {
	mu       sync.Mutex
	calls    int
	hits     int
	empty    int
	skipped  int
	failed   int
	fallback int
}

func (s *recallCallStats) observe(d entity.RecallDiagnostics) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	switch d.Status {
	case entity.RecallStatusHit:
		s.hits++
	case entity.RecallStatusEmpty:
		s.empty++
	case entity.RecallStatusSkipped:
		s.skipped++
	case entity.RecallStatusUnavailable:
		s.failed++
	}
	if d.FallbackReason != "" {
		s.fallback++
	}
}

func (s *recallCallStats) fields() []zap.Field {
	s.mu.Lock()
	defer s.mu.Unlock()
	return []zap.Field{
		logger.I("recall_calls", s.calls),
		logger.I("recall_hit_calls", s.hits),
		logger.I("recall_empty_calls", s.empty),
		logger.I("recall_skipped_calls", s.skipped),
		logger.I("recall_failed_calls", s.failed),
		logger.I("recall_fallback_calls", s.fallback),
	}
}

func logOutcome(ctx context.Context, msg entity.Message, oc Outcome, extra ...zap.Field) {
	l := logger.From(ctx)
	fields := []zap.Field{
		logger.S("message_id", msg.MessageID),
		logger.S("group_id", msg.GroupID),
		logger.S("user_id", msg.UserID),
		logger.S("outcome", string(oc)),
	}
	fields = append(fields, extra...)
	if isWarnOutcome(oc) {
		l.Warn("消息结局", fields...)
		return
	}
	l.Info("消息结局", fields...)
}
