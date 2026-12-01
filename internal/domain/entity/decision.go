package entity

// Decision 表示回复触发判断的决策结果。
type Decision struct {
	Reply  bool
	Reason DecisionReason
}

// DecisionReason 表示触发决策原因的稳定字符串标识。
type DecisionReason string

const (
	DecisionReasonMentionForced DecisionReason = "mention_forced"
	DecisionReasonAutoPass      DecisionReason = "auto_pass"
	DecisionReasonNotTriggered  DecisionReason = "not_triggered"
	DecisionReasonLowEnergy     DecisionReason = "low_energy"
	DecisionReasonCooldown      DecisionReason = "cooldown"
	DecisionReasonQuietHours    DecisionReason = "quiet_hours"
	DecisionReasonShortMessage  DecisionReason = "short_message"
)
