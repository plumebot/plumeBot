package request

type Persona struct {
	Name         string `json:"name"`
	SystemPrompt string `json:"system_prompt"`
}

type GroupProfile struct {
	Culture     string   `json:"culture"`
	Topics      []string `json:"topics"`
	ActiveHours string   `json:"active_hours"`
	Rules       []string `json:"rules"`
	Atmosphere  []string `json:"atmosphere"`
}

type Jargon struct {
	Jargon string `json:"jargon"`
}

type MemberFact struct {
	GroupID string `json:"group_id"`
	UserID  string `json:"user_id"`
	Fact    string `json:"fact"`
}

type GroupRemark struct {
	Remark string `json:"remark"`
}

type MemberRemark struct {
	GroupID string `json:"group_id"`
	UserID  string `json:"user_id"`
	Remark  string `json:"remark"`
}

type DirectorySync struct {
	TargetType string `json:"target_type"`
	GroupID    string `json:"group_id"`
	UserID     string `json:"user_id"`
}
