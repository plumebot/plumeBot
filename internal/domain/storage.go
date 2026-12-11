package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// Storage 定义主库核心业务与管理配置的持久化接口。
type Storage interface {
	SaveMessage(ctx context.Context, sessionKey string, msg entity.Message) error
	GetMessages(ctx context.Context, sessionKey string, limit int, offset int) ([]entity.Message, error)
	UpdateMessageParts(ctx context.Context, messageID string, parts []entity.ContentPart) error

	SaveSummary(ctx context.Context, summary entity.Summary) error
	ListSummaries(ctx context.Context, chatID string, limit int) ([]entity.Summary, error)

	UpsertGroupProfile(ctx context.Context, profile entity.GroupProfile) error
	GetGroupProfile(ctx context.Context, groupID string) (*entity.GroupProfile, error)

	AddJargon(ctx context.Context, groupID string, jargon string) error
	ListJargon(ctx context.Context, groupID string) ([]string, error)
	DeleteJargon(ctx context.Context, groupID string, jargon string) error
	ListConfirmedJargon(ctx context.Context, groupID string) ([]string, error)
	ConfirmJargon(ctx context.Context, groupID, jargon string) error

	AddMemberFact(ctx context.Context, groupID, userID, fact string) error
	ListMemberFacts(ctx context.Context, groupID, userID string) ([]string, error)
	DeleteMemberFact(ctx context.Context, groupID, userID, fact string) error

	InsertPersona(ctx context.Context, persona entity.Persona) (int64, error)
	UpdatePersona(ctx context.Context, persona entity.Persona) error
	GetPersona(ctx context.Context, id int64) (*entity.Persona, error)
	GetPersonaByAgent(ctx context.Context, agent string) (*entity.Persona, error)

	UpsertBotState(ctx context.Context, state entity.BotState) error
	GetBotState(ctx context.Context, groupID string) (*entity.BotState, error)

	UpsertGroupConfig(ctx context.Context, cfg entity.GroupConfig) error
	GetGroupConfig(ctx context.Context, groupID string) (*entity.GroupConfig, error)
	DeleteGroupConfig(ctx context.Context, groupID string) error

	UpsertChatGroupMeta(ctx context.Context, groupID, name string, lastActiveAt int64) error
	GetChatGroupMeta(ctx context.Context, groupID string) (*entity.ChatGroupMeta, error)
	SyncChatGroupName(ctx context.Context, groupID, name string) (*entity.ChatGroupMeta, error)
	UpdateChatGroupRemark(ctx context.Context, groupID, remark string) (*entity.ChatGroupMeta, error)
	UpsertChatMemberMeta(ctx context.Context, groupID, userID, displayName string, lastActiveAt int64) error
	SyncChatMemberName(ctx context.Context, groupID, userID, displayName string) (*entity.ChatMemberMeta, error)
	UpdateChatMemberRemark(ctx context.Context, groupID, userID, remark string) (*entity.ChatMemberMeta, error)
	ListGroupSummaries(ctx context.Context) (*entity.GroupSummaryList, error)
	ListFactMembers(ctx context.Context, groupID string) ([]entity.FactMemberSummary, error)
	ListChatGroupMetas(ctx context.Context) (map[string]entity.ChatGroupMeta, error)
	ListChatMemberMetas(ctx context.Context, groupID string) (map[string]entity.ChatMemberMeta, error)

	ListPersonas(ctx context.Context) ([]entity.Persona, error)
	UpsertPersona(ctx context.Context, persona entity.Persona) error

	ListJargonWithStatus(ctx context.Context, groupID string) ([]entity.Jargon, error)
	DeleteGroupProfile(ctx context.Context, groupID string) error

	GetAdminUserByName(ctx context.Context, username string) (*entity.AdminUser, error)
	CreateAdminUser(ctx context.Context, u entity.AdminUser) (int64, error)
	ListAdminUsers(ctx context.Context) ([]entity.AdminUser, error)
	UpdateAdminUserPassword(ctx context.Context, username, hash string) error

	GetAgentPlatform(ctx context.Context, agent string) (*entity.AgentPlatform, error)
	UpsertAgentPlatform(ctx context.Context, binding entity.AgentPlatform) error
	// SwitchAgentPlatform 在单事务内切换绑定平台，跨平台变更时清空未执行定时计划。
	SwitchAgentPlatform(ctx context.Context, agent, platform string) (entity.AgentPlatformSwitch, error)
	// ActivateAgentPlatform 记录当前生效平台，并在首次初始化或跨平台重启后兜底清理定时计划。
	ActivateAgentPlatform(ctx context.Context, agent, platform string) (seeded bool, clearedSchedules int64, err error)
	ListAgentPlatforms(ctx context.Context) ([]entity.AgentPlatform, error)
	DeleteAllPluginSchedules(ctx context.Context) (int64, error)

	GetPlatformConfig(ctx context.Context, name string) (*entity.PlatformConfig, error)
	CreatePlatformConfig(ctx context.Context, cfg entity.PlatformConfig) error
	UpsertPlatformConfig(ctx context.Context, cfg entity.PlatformConfig) error
	DeletePlatformConfig(ctx context.Context, name string) error
	ListPlatformConfigRefAgents(ctx context.Context, name string) ([]string, error)
	SeedPlatformConfigIfNotExists(ctx context.Context, cfg entity.PlatformConfig) (seeded bool, err error)
	ListPlatformConfigs(ctx context.Context) ([]entity.PlatformConfig, error)

	GetLLMModel(ctx context.Context, name string) (*entity.LLMModel, error)
	ListLLMModels(ctx context.Context) ([]entity.LLMModel, error)
	CreateLLMModel(ctx context.Context, model entity.LLMModel) error
	UpsertLLMModel(ctx context.Context, model entity.LLMModel) error
	DeleteLLMModel(ctx context.Context, name string) error

	GetLLMSettings(ctx context.Context) (*entity.LLMSettings, error)
	UpsertLLMSettings(ctx context.Context, settings entity.LLMSettings) error

	GetAgent(ctx context.Context, name string) (*entity.AgentProfile, error)
	GetActiveAgent(ctx context.Context) (*entity.AgentProfile, error)
	ListAgents(ctx context.Context) ([]entity.AgentProfile, error)
	CreateAgent(ctx context.Context, profile entity.AgentProfile) error
	UpdateAgent(ctx context.Context, profile entity.AgentProfile) (entity.AgentUpdateResult, error)
	ActivateAgent(ctx context.Context, name string) (entity.AgentActivateResult, error)
	DeleteAgent(ctx context.Context, name string) error
	// SeedLLMAndAgentIfEmpty 启动期在对应表为空时导入默认模型池、全局设置与 Agent。
	SeedLLMAndAgentIfEmpty(ctx context.Context, seed entity.LLMAndAgentSeed) (entity.LLMAndAgentSeedResult, error)

	Close() error
}
