package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// Storage 持久化接口，覆盖主库核心业务与管理配置表（召回索引与插件定时计划另有独立消费侧接口）。
type Storage interface {
	// ── messages ──
	// SaveMessage 按显式会话键保存消息；私聊 bot 回复需使用触发用户的会话键。
	SaveMessage(ctx context.Context, sessionKey string, msg entity.Message) error
	// GetMessages 按会话键获取最近消息，按时间倒序，支持分页（limit/offset）。
	GetMessages(ctx context.Context, sessionKey string, limit int, offset int) ([]entity.Message, error)
	// UpdateMessageParts 覆盖一条消息的内容段（P6-001 B-025：图片描述写回 messages.parts）。
	// 幂等：message_id 不存在时不做任何事、不报错。
	UpdateMessageParts(ctx context.Context, messageID string, parts []entity.ContentPart) error

	// ── conversation_summary ──
	// SaveSummary 归档一条摘要（(chat_id, seq) 冲突时覆盖，幂等）。
	SaveSummary(ctx context.Context, summary entity.Summary) error
	// ListSummaries 返回指定会话最新的 limit 条归档摘要（时间序）。
	ListSummaries(ctx context.Context, chatID string, limit int) ([]entity.Summary, error)

	// ── group_profile ──
	UpsertGroupProfile(ctx context.Context, profile entity.GroupProfile) error
	GetGroupProfile(ctx context.Context, groupID string) (*entity.GroupProfile, error)

	// ── group_jargon ──
	AddJargon(ctx context.Context, groupID string, jargon string) error
	ListJargon(ctx context.Context, groupID string) ([]string, error)
	DeleteJargon(ctx context.Context, groupID string, jargon string) error
	// ListConfirmedJargon 列出指定群内已确认（status='confirmed'）的黑话。
	// P6 prompt 组装只暴露 confirmed 黑话（pending 待人工审核）。
	ListConfirmedJargon(ctx context.Context, groupID string) ([]string, error)
	// ConfirmJargon 把一条黑话置为 confirmed；黑话不存在时返回 entity.ErrNotFound。
	ConfirmJargon(ctx context.Context, groupID, jargon string) error

	// ── member_facts ──
	AddMemberFact(ctx context.Context, groupID, userID, fact string) error
	ListMemberFacts(ctx context.Context, groupID, userID string) ([]string, error)
	DeleteMemberFact(ctx context.Context, groupID, userID, fact string) error

	// ── persona ──
	InsertPersona(ctx context.Context, persona entity.Persona) (int64, error)
	UpdatePersona(ctx context.Context, persona entity.Persona) error
	GetPersona(ctx context.Context, id int64) (*entity.Persona, error)
	// GetPersonaByAgent 按绑定的 agent 名查询人格模板；不存在时返回 entity.ErrNotFound。
	GetPersonaByAgent(ctx context.Context, agent string) (*entity.Persona, error)

	// ── bot_state ──
	UpsertBotState(ctx context.Context, state entity.BotState) error
	GetBotState(ctx context.Context, groupID string) (*entity.BotState, error)

	// ── group_config ──
	UpsertGroupConfig(ctx context.Context, cfg entity.GroupConfig) error
	GetGroupConfig(ctx context.Context, groupID string) (*entity.GroupConfig, error)

	// ── admin 管理后端扩展（P7-001）──

	// ── group_config (admin) ──
	// ListGroupConfigs 列出全部已配置群的静态配置（管理面；未配置群不出现）。
	ListGroupConfigs(ctx context.Context) ([]entity.GroupConfig, error)
	// DeleteGroupConfig 删除单群配置行（恢复全局兜底）；不存在时返回 entity.ErrNotFound。
	DeleteGroupConfig(ctx context.Context, groupID string) error

	// ── persona (admin) ──
	// ListPersonas 列出全部人格模板。
	ListPersonas(ctx context.Context) ([]entity.Persona, error)
	// UpsertPersona 按 agent 幂等写人格模板（存在更新、不存在插入，免两段查 id）。
	UpsertPersona(ctx context.Context, persona entity.Persona) error

	// ── group_jargon (admin) ──
	// ListJargonWithStatus 列出指定群全部黑话（含审核状态，管理面视图）。
	ListJargonWithStatus(ctx context.Context, groupID string) ([]entity.Jargon, error)

	// ── group_profile (admin) ──
	// DeleteGroupProfile 删除单群画像（恢复「无画像」态）；不存在时返回 entity.ErrNotFound。
	DeleteGroupProfile(ctx context.Context, groupID string) error

	// ── admin_user ──
	// GetAdminUserByName 按用户名查询管理员账号；不存在时返回 entity.ErrNotFound。
	GetAdminUserByName(ctx context.Context, username string) (*entity.AdminUser, error)
	// CreateAdminUser 创建管理员账号；username 冲突（UNIQUE）时返回 entity.ErrConflict。
	CreateAdminUser(ctx context.Context, u entity.AdminUser) (int64, error)
	// ListAdminUsers 列出全部管理员账号（注册门控用）。
	ListAdminUsers(ctx context.Context) ([]entity.AdminUser, error)
	// UpdateAdminUserPassword 更新指定用户的密码散列；用户名不存在时返回 entity.ErrNotFound。
	UpdateAdminUserPassword(ctx context.Context, username, hash string) error

	// ── agent_platform ──
	// GetAgentPlatform 按绑定的 agent 名查询平台绑定关系（首尾空白自动裁剪）；不存在时返回 entity.ErrNotFound。
	GetAgentPlatform(ctx context.Context, agent string) (*entity.AgentPlatform, error)
	// UpsertAgentPlatform 按 agent 幂等写入或更新平台绑定关系（Agent 与 Platform 须非空；UpdatedAt <= 0 时自动填充当前 Unix 秒）。
	UpsertAgentPlatform(ctx context.Context, binding entity.AgentPlatform) error
	// SwitchAgentPlatform 在单事务内读取原绑定、跨平台变更时清空未执行定时计划并更新目标绑定平台（保留原 active_platform 待重启核销）。
	SwitchAgentPlatform(ctx context.Context, agent, platform string) (entity.AgentPlatformSwitch, error)
	// ActivateAgentPlatform 在连接器构造成功后单事务完成首次 seed 或跨平台重启后的定时计划兜底清理，并记录当前生效的 active_platform。
	ActivateAgentPlatform(ctx context.Context, agent, platform string) (seeded bool, clearedSchedules int64, err error)
	// ListAgentPlatforms 列出全部 Agent 平台绑定关系（按 agent 升序）。
	ListAgentPlatforms(ctx context.Context) ([]entity.AgentPlatform, error)
	// DeleteAllPluginSchedules 清空全部未执行的插件定时计划并返回清理条数（供平台绑定切换时消除跨平台残留计划）。
	DeleteAllPluginSchedules(ctx context.Context) (int64, error)

	// ── platform_configs ──
	// GetPlatformConfig 按平台标识查询连接配置；不存在时返回 entity.ErrNotFound。
	GetPlatformConfig(ctx context.Context, platform string) (*entity.PlatformConfig, error)
	// UpsertPlatformConfig 按平台标识幂等写入或更新连接配置。
	UpsertPlatformConfig(ctx context.Context, cfg entity.PlatformConfig) error
	// SeedPlatformConfigIfNotExists 当指定平台尚无持久化记录时写入初始配置（已有记录时跳过，返回 seeded=false）。
	SeedPlatformConfigIfNotExists(ctx context.Context, cfg entity.PlatformConfig) (seeded bool, err error)
	// ListPlatformConfigs 列出全部已持久化的平台连接配置（按 platform 升序）。
	ListPlatformConfigs(ctx context.Context) ([]entity.PlatformConfig, error)

	// ── llm_models（P10-001）──
	// GetLLMModel 按名称查询模型端点配置；不存在返回 entity.ErrNotFound。
	GetLLMModel(ctx context.Context, name string) (*entity.LLMModel, error)
	// ListLLMModels 列出全部模型端点配置（按 name 升序）。
	ListLLMModels(ctx context.Context) ([]entity.LLMModel, error)
	// CreateLLMModel 新增模型端点配置；重名时返回 entity.ErrConflict。
	CreateLLMModel(ctx context.Context, model entity.LLMModel) error
	// UpsertLLMModel 幂等写入或更新指定模型端点配置。
	UpsertLLMModel(ctx context.Context, model entity.LLMModel) error
	// DeleteLLMModel 删除指定模型端点配置；不存在返回 entity.ErrNotFound，被引用时返回 entity.ErrConflict。
	DeleteLLMModel(ctx context.Context, name string) error

	// ── llm_settings（P10-001）──
	// GetLLMSettings 读取全局 LLM 与向量底座设置；尚未初始化时返回 entity.ErrNotFound。
	GetLLMSettings(ctx context.Context) (*entity.LLMSettings, error)
	// UpsertLLMSettings 写入或更新全局 LLM 与向量底座设置（单行 id=1）。
	UpsertLLMSettings(ctx context.Context, settings entity.LLMSettings) error

	// ── agents（P10-001，单条 LEFT JOIN 聚合与单事务 CRUD）──
	// GetAgent 按名称查询完整 Agent 聚合视图（agents + persona + agent_platform）；不存在返回 entity.ErrNotFound。
	GetAgent(ctx context.Context, name string) (*entity.AgentProfile, error)
	// GetActiveAgent 查询当前全局唯一生效（is_active=1）的 Agent 聚合视图；不存在返回 entity.ErrNotFound。
	GetActiveAgent(ctx context.Context) (*entity.AgentProfile, error)
	// ListAgents 列出全部 Agent 聚合视图（按 is_active DESC, created_at ASC, name ASC）。
	ListAgents(ctx context.Context) ([]entity.AgentProfile, error)
	// CreateAgent 单事务创建 Agent 主表、人设（persona）与平台绑定（agent_platform）；重名或活跃冲突返回 entity.ErrConflict。
	CreateAgent(ctx context.Context, profile entity.AgentProfile) error
	// UpdateAgent 单事务更新 Agent 主表、人设与平台绑定；若为活跃/待核销跨平台变更则清理未执行定时计划。
	UpdateAgent(ctx context.Context, profile entity.AgentProfile) (entity.AgentUpdateResult, error)
	// ActivateAgent 单事务切换全局唯一活跃 Agent，并在跨平台时清理未执行定时计划。
	ActivateAgent(ctx context.Context, name string) (entity.AgentActivateResult, error)
	// DeleteAgent 单事务级联删除指定非活跃 Agent（agents + persona + agent_platform）；活跃 Agent 禁删返回 entity.ErrConflict。
	DeleteAgent(ctx context.Context, name string) error
	// SeedLLMAndAgentIfEmpty 启动期在对应表为空时无感导入模型池、全局设置与默认 Agent（不覆盖已有 persona/agent_platform）。
	SeedLLMAndAgentIfEmpty(ctx context.Context, seed entity.LLMAndAgentSeed) (entity.LLMAndAgentSeedResult, error)

	// Close 关闭数据库连接。
	Close() error
}
