package entity

// DefaultRecallMinSimilarity 是全局向量检索相似度下限默认值（与 config.default.yaml 保持一致）。
const DefaultRecallMinSimilarity = 0.45

// LLMModel 表示全局模型端点池中的单个 OpenAI 兼容模型配置（纯领域实体，无 json tag）。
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

// LLMSettings 表示全局 LLM 与记忆向量检索底座设置（单行 id=1）。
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

// AgentProfile 表示单条 LEFT JOIN 聚合的完整智能体配置视图（agents + persona + agent_platform）。
type AgentProfile struct {
	Name           string
	DisplayName    string
	Description    string
	SystemPrompt   string
	IsActive       bool
	Platform       string
	ActivePlatform string
	ChatModel      string
	VisionModel    string
	Temperature    *float64
	MaxTokens      int
	ToolsEnabled   []string
	Prompt         AgentPromptConfig
	CreatedAt      int64
	UpdatedAt      int64
}

// AgentUpdateResult 描述一次单事务更新 Agent 聚合配置的结果。
type AgentUpdateResult struct {
	Agent            AgentProfile
	PlatformChanged  bool
	ClearedSchedules int64
}

// AgentActivateResult 描述一次单事务切换全局唯一活跃 Agent 的结果。
type AgentActivateResult struct {
	Agent            AgentProfile
	PrevActiveAgent  string
	PrevPlatform     string
	PlatformChanged  bool
	ClearedSchedules int64
}

// LLMAndAgentSeed 描述启动期从原始 config.yaml 导入数据库模型的种子数据。
type LLMAndAgentSeed struct {
	Models   []LLMModel
	Settings LLMSettings
	Agent    AgentProfile
}

// LLMAndAgentSeedResult 记录一次首启 Seed 的实际写入统计。
type LLMAndAgentSeedResult struct {
	SeededModels   int
	SeededSettings bool
	SeededAgent    bool
}

// AvailableTool 描述一个已注册到工具注册表的 AI 工具元信息（纯结构，无 json tag）。
type AvailableTool struct {
	Name        string
	Description string
}

// LLMModelView 是管理端展示用的模型端点脱敏视图（不含明文 APIKey）。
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

// LLMModelUpdate 是管理端更新模型端点配置的入参载体（留空保留原密钥，ClearAPIKey=true 显式清空）。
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

// LLMModelUpdateResult 是更新模型端点配置后的返回结果。
type LLMModelUpdateResult struct {
	Model           LLMModelView
	Reloaded        bool
	RestartRequired bool
}

// LLMSettingsView 是管理端展示用的全局 LLM 与向量设置视图（含可用工具清单）。
type LLMSettingsView struct {
	TimeoutSeconds      int
	EmbeddingModel      string
	RecallMinSimilarity float64
	UpdatedAt           int64
	AvailableTools      []AvailableTool
}

// LLMSettingsUpdate 是管理端更新全局 LLM 与向量设置的入参载体。
type LLMSettingsUpdate struct {
	TimeoutSeconds      int
	EmbeddingModel      string
	RecallMinSimilarity *float64
}

// LLMSettingsUpdateResult 是更新全局 LLM 与向量设置后的返回结果。
type LLMSettingsUpdateResult struct {
	Settings        LLMSettingsView
	Reloaded        bool
	RestartRequired bool
}

// AgentProfileView 是管理端展示用的完整智能体配置视图（含 RestartPending 标志）。
type AgentProfileView struct {
	Name           string
	DisplayName    string
	Description    string
	SystemPrompt   string
	IsActive       bool
	Platform       string
	ActivePlatform string
	RestartPending bool
	ChatModel      string
	VisionModel    string
	Temperature    *float64
	MaxTokens      int
	ToolsEnabled   []string
	Prompt         AgentPromptConfig
	CreatedAt      int64
	UpdatedAt      int64
}

// AgentList 是管理端查询全部智能体时的汇总视图。
type AgentList struct {
	Items           []AgentProfileView
	ActiveAgent     string
	RuntimePlatform string
}

// AgentMutationResult 是更新或激活智能体后的返回结果（含热重载与跨平台重启状态）。
type AgentMutationResult struct {
	Agent            AgentProfileView
	Reloaded         bool
	ClearedSchedules int64
	RestartRequired  bool
}
