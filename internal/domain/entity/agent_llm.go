package entity

// DefaultRecallMinSimilarity 是全局向量检索相似度下限默认值。
const DefaultRecallMinSimilarity = 0.45

// LLMModel 表示模型端点池中的单个 OpenAI 兼容模型配置。
type LLMModel struct {
	Name        string
	Provider    string
	BaseURL     string
	APIKey      string
	Model       string
	Temperature *float64
	MaxTokens   int
	UpdatedAt   int64
}

// LLMSettings 表示全局 LLM 与向量检索设置。
type LLMSettings struct {
	TimeoutSeconds      int
	EmbeddingModel      string
	RecallMinSimilarity float64
	UpdatedAt           int64
}

// AgentPromptConfig 表示单个 Agent 的 Prompt 组装预算配置。
type AgentPromptConfig struct {
	FactsPerMember       int
	JargonCap            int
	DescribeRecentRounds int
	DescribePerTurnCap   int
}

// AgentProfile 表示聚合后的完整智能体配置。
type AgentProfile struct {
	Name                      string
	DisplayName               string
	Description               string
	SystemPrompt              string
	IsActive                  bool
	Platform                  string
	ActivePlatform            string
	PlatformConfig            string
	PlatformConfigDisplayName string
	ActivePlatformConfig      string
	ChatModel                 string
	VisionModel               string
	Temperature               *float64
	MaxTokens                 int
	ToolsEnabled              []string
	Prompt                    AgentPromptConfig
	CreatedAt                 int64
	UpdatedAt                 int64
}

type AgentUpdateResult struct {
	Agent            AgentProfile
	PlatformChanged  bool
	ClearedSchedules int64
}

type AgentActivateResult struct {
	Agent            AgentProfile
	PrevActiveAgent  string
	PrevPlatform     string
	PlatformChanged  bool
	ClearedSchedules int64
}

type LLMAndAgentSeed struct {
	Models   []LLMModel
	Settings LLMSettings
	Agent    AgentProfile
}

type LLMAndAgentSeedResult struct {
	SeededModels   int
	SeededSettings bool
	SeededAgent    bool
}

type AvailableTool struct {
	Name        string
	Description string
}

// LLMModelView 是模型端点的脱敏视图，不含明文 APIKey。
type LLMModelView struct {
	Name          string
	Provider      string
	BaseURL       string
	Model         string
	APIKeySet     bool
	APIKeyMasked  string
	EnvOverridden bool
	Temperature   *float64
	MaxTokens     int
	UpdatedAt     int64
}

// LLMModelUpdate 是更新模型端点的入参，APIKey 留空保留原值，ClearAPIKey 为 true 时清空。
type LLMModelUpdate struct {
	Name        string
	Provider    string
	BaseURL     string
	APIKey      string
	ClearAPIKey bool
	Model       string
	Temperature *float64
	MaxTokens   int
}

type LLMModelUpdateResult struct {
	Model           LLMModelView
	Reloaded        bool
	RestartRequired bool
}

type LLMSettingsView struct {
	TimeoutSeconds      int
	EmbeddingModel      string
	RecallMinSimilarity float64
	UpdatedAt           int64
	AvailableTools      []AvailableTool
}

type LLMSettingsUpdate struct {
	TimeoutSeconds      int
	EmbeddingModel      string
	RecallMinSimilarity *float64
}

type LLMSettingsUpdateResult struct {
	Settings        LLMSettingsView
	Reloaded        bool
	RestartRequired bool
}

type AgentProfileView struct {
	Name                      string
	DisplayName               string
	Description               string
	SystemPrompt              string
	IsActive                  bool
	Platform                  string
	ActivePlatform            string
	PlatformConfig            string
	PlatformConfigDisplayName string
	ActivePlatformConfig      string
	RestartPending            bool
	ChatModel                 string
	VisionModel               string
	Temperature               *float64
	MaxTokens                 int
	ToolsEnabled              []string
	Prompt                    AgentPromptConfig
	CreatedAt                 int64
	UpdatedAt                 int64
}

type AgentList struct {
	Items                 []AgentProfileView
	ActiveAgent           string
	RuntimePlatform       string
	RuntimePlatformConfig string
}

type AgentMutationResult struct {
	Agent            AgentProfileView
	Reloaded         bool
	ClearedSchedules int64
	RestartRequired  bool
}
