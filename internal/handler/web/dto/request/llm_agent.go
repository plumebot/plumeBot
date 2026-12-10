package request

type CreateLLMModel struct {
	Name        string   `json:"name"`
	Provider    string   `json:"provider"`
	BaseURL     string   `json:"base_url"`
	APIKey      string   `json:"api_key"`
	Model       string   `json:"model"`
	Temperature *float64 `json:"temperature"`
	MaxTokens   int      `json:"max_tokens"`
}

// UpdateLLMModel 在 api_key 留空时保留原值，clear_api_key 为 true 时清空。
type UpdateLLMModel struct {
	Name        string   `json:"name"`
	Provider    string   `json:"provider"`
	BaseURL     string   `json:"base_url"`
	APIKey      string   `json:"api_key"`
	ClearAPIKey bool     `json:"clear_api_key"`
	Model       string   `json:"model"`
	Temperature *float64 `json:"temperature"`
	MaxTokens   int      `json:"max_tokens"`
}

type LLMSettings struct {
	TimeoutSeconds      int      `json:"timeout_seconds"`
	EmbeddingModel      string   `json:"embedding_model"`
	RecallMinSimilarity *float64 `json:"recall_min_similarity"`
}

type AgentPromptConfig struct {
	FactsPerMember       int `json:"facts_per_member"`
	JargonCap            int `json:"jargon_cap"`
	DescribeRecentRounds int `json:"describe_recent_rounds"`
	DescribePerTurnCap   int `json:"describe_per_turn_cap"`
}

type UpsertAgent struct {
	Name         string             `json:"name"`
	DisplayName  string             `json:"display_name"`
	Description  string             `json:"description"`
	SystemPrompt string             `json:"system_prompt"`
	Platform       string             `json:"platform"`
	PlatformConfig string             `json:"platform_config"`
	ChatModel    string             `json:"chat_model"`
	VisionModel  string             `json:"vision_model"`
	Temperature  *float64           `json:"temperature"`
	MaxTokens    int                `json:"max_tokens"`
	ToolsEnabled []string           `json:"tools_enabled"`
	Prompt       *AgentPromptConfig `json:"prompt"`
}
