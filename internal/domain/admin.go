package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// Admin 定义管理后台的配置与运行态读写接口。
type Admin interface {
	Register(ctx context.Context, username, password string) (*entity.AuthResult, error)
	Login(ctx context.Context, username, password string) (*entity.AuthResult, error)
	ChangePassword(ctx context.Context, username, oldPwd, newPwd string) error
	AuthStatus(ctx context.Context) (bool, error)

	GetGroupConfig(ctx context.Context, groupID string) (*entity.GroupConfig, error)
	UpsertGroupConfig(ctx context.Context, by string, cfg entity.GroupConfig) (*entity.GroupConfig, error)
	DeleteGroupConfig(ctx context.Context, by, groupID string) error

	ListGroupSummaries(ctx context.Context, query, scope string) (*entity.GroupSummaryList, error)
	ListFactMembers(ctx context.Context, groupID, query string) ([]entity.FactMemberSummary, error)
	UpdateGroupRemark(ctx context.Context, by, groupID, remark string) (*entity.ChatGroupMeta, error)
	UpdateMemberRemark(ctx context.Context, by, groupID, userID, remark string) (*entity.ChatMemberMeta, error)
	SyncDirectoryName(ctx context.Context, by string, req entity.DirectorySyncRequest) (*entity.DirectorySyncResult, error)

	ListPersonas(ctx context.Context) ([]entity.Persona, error)
	GetPersonaByAgent(ctx context.Context, agent string) (*entity.Persona, error)
	UpsertPersona(ctx context.Context, by string, p entity.Persona) (*entity.Persona, error)

	GetGroupProfile(ctx context.Context, groupID string) (*entity.GroupProfile, error)
	UpsertGroupProfile(ctx context.Context, by string, p entity.GroupProfile) (*entity.GroupProfile, error)
	DeleteGroupProfile(ctx context.Context, by, groupID string) error

	// status 为空或 all 时返回全部黑话，否则按状态过滤。
	ListJargonWithStatus(ctx context.Context, groupID, status string) ([]entity.Jargon, error)
	AddJargon(ctx context.Context, by, groupID, jargon string) (*entity.Jargon, error)
	DeleteJargon(ctx context.Context, by, groupID, jargon string) error
	ConfirmJargon(ctx context.Context, by, groupID, jargon string) (*entity.Jargon, error)

	ListMemberFacts(ctx context.Context, groupID, userID string) ([]string, error)
	AddMemberFact(ctx context.Context, by, groupID, userID, fact string) error
	DeleteMemberFact(ctx context.Context, by, groupID, userID, fact string) error

	GetBotState(ctx context.Context, sessionKey string) (*entity.BotState, error)

	ListSessions(ctx context.Context) []entity.SessionOverview
	GetSessionWindow(ctx context.Context, sessionKey string) []entity.SessionMessage
	GetSessionSummaries(ctx context.Context, sessionKey string) []entity.SessionSummary

	ListPlatformConfigs(ctx context.Context) (*entity.PlatformConfigList, error)
	GetPlatformConfig(ctx context.Context, name string) (*entity.PlatformConfigView, error)
	CreatePlatformConfig(ctx context.Context, by string, in entity.PlatformConfigUpdate) (*entity.PlatformConfigView, error)
	UpdatePlatformConfig(ctx context.Context, by string, in entity.PlatformConfigUpdate) (*entity.PlatformConfigUpdateResult, error)
	DeletePlatformConfig(ctx context.Context, by, name string) error
	ListAgentPlatforms(ctx context.Context) (*entity.AgentPlatformList, error)
	GetAgentPlatform(ctx context.Context, agent string) (*entity.AgentPlatform, error)
	SetAgentPlatform(ctx context.Context, by, agent, target string) (*entity.AgentPlatformSetResult, error)

	StartQRConnect(ctx context.Context, by string, in entity.QRConnectStartRequest) (*entity.QRSessionView, error)
	PollQRConnect(ctx context.Context, by, sessionID string) (*entity.QRSessionPollView, error)
	CancelQRConnect(ctx context.Context, sessionID string) error

	ListLLMModels(ctx context.Context) ([]entity.LLMModelView, error)
	CreateLLMModel(ctx context.Context, by string, in entity.LLMModel) (*entity.LLMModelView, error)
	UpdateLLMModel(ctx context.Context, by string, in entity.LLMModelUpdate) (*entity.LLMModelUpdateResult, error)
	DeleteLLMModel(ctx context.Context, by, name string) error
	GetLLMSettings(ctx context.Context) (*entity.LLMSettingsView, error)
	UpdateLLMSettings(ctx context.Context, by string, in entity.LLMSettingsUpdate) (*entity.LLMSettingsUpdateResult, error)

	ListAgents(ctx context.Context) (*entity.AgentList, error)
	GetAgent(ctx context.Context, name string) (*entity.AgentProfileView, error)
	CreateAgent(ctx context.Context, by string, in entity.AgentProfile) (*entity.AgentProfileView, error)
	UpdateAgent(ctx context.Context, by string, in entity.AgentProfile) (*entity.AgentMutationResult, error)
	ActivateAgent(ctx context.Context, by, name string) (*entity.AgentMutationResult, error)
	DeleteAgent(ctx context.Context, by, name string) error
}

// AgentRuntimeReloader 热重建当前活跃 Agent 的运行态推理与组装组件。
type AgentRuntimeReloader interface {
	ReloadActiveAgent(ctx context.Context) error
}

// SessionWindowReader 提供内存上下文窗口的只读访问。
type SessionWindowReader interface {
	GetWindow(ctx context.Context, sessionID string) ([]entity.Message, error)
	ListSessions() []string
}

// GroupProfileInvalidator 使指定群的群画像内存缓存失效。
type GroupProfileInvalidator interface {
	InvalidateGroupProfile(groupID string)
}

// GroupConfigInvalidator 使指定群的配置内存缓存失效。
type GroupConfigInvalidator interface {
	InvalidateGroupConfig(groupID string)
}

// SessionSummaryReader 提供会话摘要热链的只读访问。
type SessionSummaryReader interface {
	GetSummaries(ctx context.Context, chatID string) []entity.Summary
}
