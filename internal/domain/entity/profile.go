package entity

// GroupProfile 表示群聊画像，黑话词典另存 group_jargon 表。
type GroupProfile struct {
	GroupID     string
	Culture     string
	Topics      []string
	ActiveHours string
	Rules       []string
	Atmosphere  []string
}

// Persona 表示绑定到指定 Agent 的人格模板。
type Persona struct {
	ID           int64
	Agent        string
	Name         string
	SystemPrompt string
}
