package request

import (
	"bytes"
	"encoding/json"
	"errors"
)

// NonNullInt 拒绝显式 JSON null（避免前端 NaN 序列化为 null 后被静默解码成 0）。
// 当请求体完全省略该字段时不会触发 UnmarshalJSON，字段仍保持 Go 零值 0。
type NonNullInt int

func (n *NonNullInt) UnmarshalJSON(b []byte) error {
	trimmed := bytes.TrimSpace(b)
	if bytes.Equal(trimmed, []byte("null")) {
		return errors.New("整数字段不能为 null")
	}
	var v int
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return err
	}
	*n = NonNullInt(v)
	return nil
}

// GroupConfig 群配置 PUT 请求体（P7-001）。group_id 由 path 提供，不进 body；
// 字段语义与 DB/entity 对齐：0/空 = 走全局，group_mgmt_enabled 为显式开关。
type GroupConfig struct {
	Mode              string     `json:"mode"`
	EnergyMax         NonNullInt `json:"energy_max"`
	EnergyCost        NonNullInt `json:"energy_cost"`
	EnergyRecover     NonNullInt `json:"energy_recover"`
	EnergyThreshold   NonNullInt `json:"energy_threshold"`
	CooldownSeconds   NonNullInt `json:"cooldown_seconds"`
	ConsecutiveLimit  NonNullInt `json:"consecutive_limit"`
	RestSeconds       NonNullInt `json:"rest_seconds"`
	QuietHoursStart   string     `json:"quiet_hours_start"`
	QuietHoursEnd     string     `json:"quiet_hours_end"`
	ShortMessageChars NonNullInt `json:"short_message_chars"`
	GroupMgmtEnabled  NonNullInt `json:"group_mgmt_enabled"`
}