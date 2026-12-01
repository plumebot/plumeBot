package entity

// GroupConfig 表示单群静态配置，数值为 0 或字符串为空表示沿用全局配置。
type GroupConfig struct {
	GroupID           string
	Mode              string // mention / auto，空沿用全局
	EnergyMax         int
	EnergyCost        int
	EnergyRecover     int // 点/分钟
	EnergyThreshold   int
	CooldownSeconds   int
	ConsecutiveLimit  int
	RestSeconds       int
	QuietHoursStart   string // "HH:MM"
	QuietHoursEnd     string // "HH:MM"
	ShortMessageChars int
	GroupMgmtEnabled  int // 显式开关：0 关，1 开（默认）
}
