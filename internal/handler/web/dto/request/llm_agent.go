package request

// CreateLLMModel 是新增模型端点（POST /api/v1/llm/models）的请求体。
type CreateLLMModel struct {
	Name        string   `json:"name"`
	Provider    string   `json:"provider"`
	BaseURL     string   `json:"base_url"`
	APIKey      string   `json:"api_key"`
	Model       string   `json:"model"`
	Temperature *float64 `json:"temperature"`
	MaxTokens   int      `json:"max_tokens"`
}

// UpdateLLMModel 是更新指定模型端点（PUT /api/v1/llm/models/:name）的请求体。
// api_key 留空保留现有密钥，clear_api_key=true 时显式清空。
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

// LLMSettings 是更新全局 LLM 与向量底座设置（PUT /api/v1/llm/settings）的请求体。
type LLMSettings struct {
	TimeoutSeconds      int      `json:"timeout_seconds"`
	EmbeddingModel      string   `json:"embedding_model"`
	RecallMinSimilarity *float64 `json:"recall_min_similarity"`
}

// AgentPromptConfig 是单个智能体的 Prompt 注入预算配置请求段。
type AgentPromptConfig struct {
	FactsPerMember       int `json:"facts_per_member"`
	JargonCap            int `json:"jargon_cap"`
	DescribeRecentRounds int `json:"describe_recent_rounds"`
	DescribePerTurnCap   int `json:"describe_per_turn_cap"`
}

// UpsertAgent 是创建（POST /api/v1/agents）或更新（PUT /api/v1/agents/:name）智能体的请求体。
type UpsertAgent struct {
	Name         string             `json:"name"`
	DisplayName  string             `json:"display_name"`
	Description  string             `json:"description"`
	SystemPrompt string             `json:"system_prompt"`
	Platform     string             `json:"platform"`
	ChatModel    string             `json:"chat_model"`
	VisionModel  string             `json:"vision_model"`
	Temperature  *float64           `json:"temperature"`
	MaxTokens    int                `json:"max_tokens"`
	ToolsEnabled []string           `json:"tools_enabled"`
	Prompt       *AgentPromptConfig `json:"prompt"`
}
