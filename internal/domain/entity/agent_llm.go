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
