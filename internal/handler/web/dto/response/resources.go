package response

import (
	"encoding/json"
	"time"
)

type Items[T any] struct {
	Items []T `json:"items"`
}

type GroupConfig struct {
	GroupID           string `json:"group_id"`
	Mode              string `json:"mode"`
	EnergyMax         int    `json:"energy_max"`
	EnergyCost        int    `json:"energy_cost"`
	EnergyRecover     int    `json:"energy_recover"`
	EnergyThreshold   int    `json:"energy_threshold"`
	CooldownSeconds   int    `json:"cooldown_seconds"`
	ConsecutiveLimit  int    `json:"consecutive_limit"`
	RestSeconds       int    `json:"rest_seconds"`
	QuietHoursStart   string `json:"quiet_hours_start"`
	QuietHoursEnd     string `json:"quiet_hours_end"`
	ShortMessageChars int    `json:"short_message_chars"`
	GroupMgmtEnabled  int    `json:"group_mgmt_enabled"`
	Configured        bool   `json:"configured"`
}

type Persona struct {
	Agent        string `json:"agent"`
	Name         string `json:"name"`
	SystemPrompt string `json:"system_prompt"`
}

type GroupProfile struct {
	Culture     string   `json:"culture"`
	Topics      []string `json:"topics"`
	ActiveHours string   `json:"active_hours"`
	Rules       []string `json:"rules"`
	Atmosphere  []string `json:"atmosphere"`
	Configured  bool     `json:"configured"`
}

type Jargon struct {
	Jargon string `json:"jargon"`
	Status string `json:"status"`
}

type MemberFact struct {
	Fact string `json:"fact"`
}

type BotState struct {
	GroupID string          `json:"group_id"`
	State   json.RawMessage `json:"state"`
}

type LogEntry struct {
	TS      time.Time      `json:"ts"`
	Level   string         `json:"level"`
	Message string         `json:"message"`
	TraceID string         `json:"trace_id,omitempty"`
	Fields  map[string]any `json:"fields,omitempty"`
}

type LogPage struct {
	Items   []LogEntry `json:"items"`
	HasMore bool       `json:"has_more"`
}

type GroupSummary struct {
	GroupID          string   `json:"group_id"`
	Name             string   `json:"name"`
	Remark           string   `json:"remark"`
	Configured       bool     `json:"configured"`
	Mode             string   `json:"mode"`
	EnergyMax        int      `json:"energy_max"`
	GroupMgmtEnabled int      `json:"group_mgmt_enabled"`
	HasProfile       bool     `json:"has_profile"`
	ProfilePreview   string   `json:"profile_preview"`
	TopicsPreview    []string `json:"topics_preview,omitempty"`
	JargonTotal      int      `json:"jargon_total"`
	JargonPending    int      `json:"jargon_pending"`
	FactMemberCount  int      `json:"fact_member_count"`
	FactCount        int      `json:"fact_count"`
	HasBotState      bool     `json:"has_bot_state"`
	LastActiveAt     int64    `json:"last_active_at"`
}

type PrivateSessionState struct {
	SessionKey   string `json:"session_key"`
	UserID       string `json:"user_id"`
	DisplayName  string `json:"display_name"`
	Remark       string `json:"remark"`
	LastActiveAt int64  `json:"last_active_at"`
}

type PrivateSessionSummary struct {
	SessionKey   string `json:"session_key"`
	UserID       string `json:"user_id"`
	DisplayName  string `json:"display_name"`
	Remark       string `json:"remark"`
	HasBotState  bool   `json:"has_bot_state"`
	LastActiveAt int64  `json:"last_active_at"`
}

type GroupSummaryList struct {
	Items                  []GroupSummary          `json:"items"`
	Total                  int                     `json:"total"`
	PrivateFactMemberCount int                     `json:"private_fact_member_count"`
	PrivateFactCount       int                     `json:"private_fact_count"`
	PrivateStateSessions   []PrivateSessionState   `json:"private_state_sessions"`
	PrivateSessions        []PrivateSessionSummary `json:"private_sessions"`
}

type FactMemberSummary struct {
	GroupID      string `json:"group_id"`
	UserID       string `json:"user_id"`
	DisplayName  string `json:"display_name"`
	Remark       string `json:"remark"`
	FactCount    int    `json:"fact_count"`
	FactPreview  string `json:"fact_preview"`
	LastActiveAt int64  `json:"last_active_at"`
}

type ChatGroupMeta struct {
	GroupID      string `json:"group_id"`
	Name         string `json:"name"`
	Remark       string `json:"remark"`
	LastActiveAt int64  `json:"last_active_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

type ChatMemberMeta struct {
	GroupID      string `json:"group_id"`
	UserID       string `json:"user_id"`
	DisplayName  string `json:"display_name"`
	Remark       string `json:"remark"`
	LastActiveAt int64  `json:"last_active_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

type DirectorySyncResult struct {
	TargetType string `json:"target_type"`
	GroupID    string `json:"group_id"`
	UserID     string `json:"user_id"`
	Name       string `json:"name"`
	Remark     string `json:"remark"`
	UpdatedAt  int64  `json:"updated_at"`
}
