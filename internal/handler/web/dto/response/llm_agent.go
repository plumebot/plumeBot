package response

// AvailableTool 是可供智能体勾选的已注册 AI 工具元信息。
type AvailableTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// LLMModelView 是模型端点池出参视图（仅返回状态标识与脱敏掩码，绝不明文回显 api_key）。
type LLMModelView struct {
	Name          string   `json:"name"`
	Provider      string   `json:"provider"`
	BaseURL       string   `json:"base_url"`
	Model         string   `json:"model"`
	APIKeySet     bool     `json:"api_key_set"`
	APIKeyMasked  string   `json:"api_key_masked"`
	EnvOverridden bool     `json:"env_overridden"`
	Temperature   *float64 `json:"temperature"`
	MaxTokens     int      `json:"max_tokens"`
	UpdatedAt     int64    `json:"updated_at"`
}

// LLMModelUpdateResult 是更新模型端点后的响应体。
type LLMModelUpdateResult struct {
	Model           LLMModelView `json:"model"`
	Reloaded        bool         `json:"reloaded"`
	RestartRequired bool         `json:"restart_required"`
}

// LLMSettingsView 是全局 LLM 与向量底座设置的响应视图。
type LLMSettingsView struct {
	TimeoutSeconds      int             `json:"timeout_seconds"`
	EmbeddingModel      string          `json:"embedding_model"`
	RecallMinSimilarity float64         `json:"recall_min_similarity"`
	UpdatedAt           int64           `json:"updated_at"`
	AvailableTools      []AvailableTool `json:"available_tools"`
}

// LLMSettingsUpdateResult 是更新全局 LLM 与向量底座设置后的响应体。
type LLMSettingsUpdateResult struct {
	Settings        LLMSettingsView `json:"settings"`
	Reloaded        bool            `json:"reloaded"`
	RestartRequired bool            `json:"restart_required"`
}

// AgentPromptConfig 是单个智能体的 Prompt 注入预算出参视图。
type AgentPromptConfig struct {
	FactsPerMember       int `json:"facts_per_member"`
	JargonCap            int `json:"jargon_cap"`
	DescribeRecentRounds int `json:"describe_recent_rounds"`
	DescribePerTurnCap   int `json:"describe_per_turn_cap"`
}

// AgentProfileView 是单个智能体聚合配置出参视图。
type AgentProfileView struct {
	Name           string            `json:"name"`
	DisplayName    string            `json:"display_name"`
	Description    string            `json:"description"`
	SystemPrompt   string            `json:"system_prompt"`
	IsActive       bool              `json:"is_active"`
	Platform       string            `json:"platform"`
	ActivePlatform string            `json:"active_platform"`
	RestartPending bool              `json:"restart_pending"`
	ChatModel      string            `json:"chat_model"`
	VisionModel    string            `json:"vision_model"`
	Temperature    *float64          `json:"temperature"`
	MaxTokens      int               `json:"max_tokens"`
	ToolsEnabled   []string          `json:"tools_enabled"`
	Prompt         AgentPromptConfig `json:"prompt"`
	CreatedAt      int64             `json:"created_at"`
	UpdatedAt      int64             `json:"updated_at"`
}

// AgentList 是智能体列表响应体。
type AgentList struct {
	Items           []AgentProfileView `json:"items"`
	ActiveAgent     string             `json:"active_agent"`
	RuntimePlatform string             `json:"runtime_platform"`
}

// AgentMutationResult 是更新或激活智能体后的响应体。
type AgentMutationResult struct {
	Agent            AgentProfileView `json:"agent"`
	Reloaded         bool             `json:"reloaded"`
	ClearedSchedules int64            `json:"cleared_schedules"`
	RestartRequired  bool             `json:"restart_required"`
}
