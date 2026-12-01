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
