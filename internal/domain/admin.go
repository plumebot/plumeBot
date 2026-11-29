package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// Admin 管理后端配置读写服务接口（P7-001 起，单 service 按配置域分组，见 docs/admin-web-api-plan.md §4.3）。
// 与 Control/Memory/LogReader 等既有接口一致：接口定义在 domain 层，实现放 service/admin
//（Service 经 NewService 注入具体依赖），handler/web 依赖本接口而非具体实现。
// 方法签名以 entity 承载通信数据（entity.AuthResult / entity.SessionOverview 等）；
// HTTP 入参/出参的 json 结构定义在 handler/web/dto（web 层职责，entity 保持纯结构）。
//
// 方法按配置域分组：auth / group_config / persona / group_profile / group_jargon /
// member_facts / bot_state(只读) / 会话窗口(只读)。
type Admin interface {
	// ── 认证域 ──
	// Register 创建首个管理员账号（空表门控，定案 J）并签发登录 token。
	// 已有任一管理员 → ErrAlreadyRegistered；同名冲突 → ErrConflict。
	Register(ctx context.Context, username, password string) (*entity.AuthResult, error)
	// Login 校验用户名/密码并签发 token；失败统一收敛为 ErrInvalidCredentials。
	Login(ctx context.Context, username, password string) (*entity.AuthResult, error)
	// ChangePassword 修改密码：先验旧码再更新散列。
	ChangePassword(ctx context.Context, username, oldPwd, newPwd string) error
	// AuthStatus 返回是否已注册管理员（前端据此显示注册还是登录表单）。
	AuthStatus(ctx context.Context) (bool, error)

	// ── group_config ──
	// ListGroupConfigs 列出全部已配置群的静态配置。
	ListGroupConfigs(ctx context.Context) ([]entity.GroupConfig, error)
	// GetGroupConfig 查询单群配置；不存在时返回 ErrNotFound。
	GetGroupConfig(ctx context.Context, groupID string) (*entity.GroupConfig, error)
	// UpsertGroupConfig 整行 upsert 单群配置（校验通过才写库）；返回校验后的最新配置。
	UpsertGroupConfig(ctx context.Context, by string, cfg entity.GroupConfig) (*entity.GroupConfig, error)
	// DeleteGroupConfig 删除单群配置（恢复全局兜底）；不存在时返回 ErrNotFound。
	DeleteGroupConfig(ctx context.Context, by, groupID string) error

	// ── persona ──
	// ListPersonas 列出全部人格模板。
	ListPersonas(ctx context.Context) ([]entity.Persona, error)
	// GetPersonaByAgent 按 agent 查询人格模板；不存在时返回 ErrNotFound。
	GetPersonaByAgent(ctx context.Context, agent string) (*entity.Persona, error)
	// UpsertPersona 按 agent 幂等写人格模板；返回校验后的最新模板。
	UpsertPersona(ctx context.Context, by string, p entity.Persona) (*entity.Persona, error)

	// ── group_profile（写/删后失效内存缓存）──
	// GetGroupProfile 查询群画像；不存在时返回 ErrNotFound。
	GetGroupProfile(ctx context.Context, groupID string) (*entity.GroupProfile, error)
	// UpsertGroupProfile 写群画像并失效内存缓存（先写库成功再失效）。
	UpsertGroupProfile(ctx context.Context, by string, p entity.GroupProfile) (*entity.GroupProfile, error)
	// DeleteGroupProfile 删除群画像并失效内存缓存；不存在时返回 ErrNotFound。
	DeleteGroupProfile(ctx context.Context, by, groupID string) error

	// ── group_jargon（审核流：管理面添加默认 confirmed）──
	// ListJargonWithStatus 列黑话；status 为空或 all 时返回全部，否则过滤 pending/confirmed。
	ListJargonWithStatus(ctx context.Context, groupID, status string) ([]entity.Jargon, error)
	// AddJargon 管理面添加黑话（默认 confirmed）；新增返回条目。
	AddJargon(ctx context.Context, by, groupID, jargon string) (*entity.Jargon, error)
	// DeleteJargon 删除黑话；不存在时返回 ErrNotFound。
	DeleteJargon(ctx context.Context, by, groupID, jargon string) error
	// ConfirmJargon 审核确认 pending → confirmed；黑话不存在时返回 ErrNotFound。
	ConfirmJargon(ctx context.Context, by, groupID, jargon string) (*entity.Jargon, error)

	// ── member_facts ──
	// ListMemberFacts 列出指定群/用户的事实。
	ListMemberFacts(ctx context.Context, groupID, userID string) ([]string, error)
	// AddMemberFact 管理面补记/纠错一条事实。
	AddMemberFact(ctx context.Context, by, groupID, userID, fact string) error
	// DeleteMemberFact 删除单条事实；不存在时返回 ErrNotFound。
	DeleteMemberFact(ctx context.Context, by, groupID, userID, fact string) error

	// ── bot_state（只读）──
	// GetBotState 按会话键查询运行态；不存在返回 ErrNotFound。
	GetBotState(ctx context.Context, sessionKey string) (*entity.BotState, error)

	// ── 会话窗口（只读，P7-003）──
	// ListSessions 返回当前持有活跃窗口的全部会话概览，按会话键升序。
	ListSessions(ctx context.Context) []entity.SessionOverview
	// GetSessionWindow 返回会话窗口内消息的只读视图（时间正序）；会话不存在/窗口为空返回空切片。
	GetSessionWindow(ctx context.Context, sessionKey string) []entity.SessionMessage
	// GetSessionSummaries 返回会话摘要热链的只读视图（旧→新），供管理前端展示「窗口之前已压缩的历史纪要」。
	// 读内存热链（会话首次访问会先从 SQLite 归档回灌最新若干条）；
	// 不区分一级压缩/二级融合（管理面只需「这里有一段更早的纪要」这一信息）。
	GetSessionSummaries(ctx context.Context, sessionKey string) []entity.SessionSummary

	// ── platform_configs & agent_platform（P9-005）──
	// ListPlatformConfigs 列出全部支持平台的连接配置视图（密钥已脱敏，含环境变量覆盖与就绪态）。
	ListPlatformConfigs(ctx context.Context) ([]entity.PlatformConfigView, error)
	// GetPlatformConfig 查询指定平台的连接配置视图；平台非法返回 ValidationError。
	GetPlatformConfig(ctx context.Context, platform string) (*entity.PlatformConfigView, error)
	// UpdatePlatformConfig 校验并更新指定平台的连接配置；密钥留空保留原值，clear_* 显式清空。
	UpdatePlatformConfig(ctx context.Context, by string, in entity.PlatformConfigUpdate) (*entity.PlatformConfigUpdateResult, error)
	// ListAgentPlatforms 列出全部 Agent 平台绑定关系与各平台就绪状态。
	ListAgentPlatforms(ctx context.Context) (*entity.AgentPlatformList, error)
	// GetAgentPlatform 查询指定 Agent 的平台绑定关系；不存在返回 ErrNotFound。
	GetAgentPlatform(ctx context.Context, agent string) (*entity.AgentPlatform, error)
	// SetAgentPlatform 更新或创建指定 Agent 的平台绑定关系；跨平台变更时先清理未执行定时计划。
	SetAgentPlatform(ctx context.Context, by, agent, platform string) (*entity.AgentPlatformSetResult, error)

	// ── llm_models & llm_settings（P10-002）──
	// ListLLMModels 列出全部模型端点配置视图（密钥已脱敏）。
	ListLLMModels(ctx context.Context) ([]entity.LLMModelView, error)
	// CreateLLMModel 新增模型端点配置；重名返回 ErrConflict。
	CreateLLMModel(ctx context.Context, by string, in entity.LLMModel) (*entity.LLMModelView, error)
	// UpdateLLMModel 校验并更新模型端点配置；被当前运行态活跃 Agent 引用时先验热重载或回滚。
	UpdateLLMModel(ctx context.Context, by string, in entity.LLMModelUpdate) (*entity.LLMModelUpdateResult, error)
	// DeleteLLMModel 删除模型端点配置；被任一 Agent 或全局向量模型引用时返回 ConflictError。
	DeleteLLMModel(ctx context.Context, by, name string) error
	// GetLLMSettings 查询全局 LLM 与向量设置及可用工具清单。
	GetLLMSettings(ctx context.Context) (*entity.LLMSettingsView, error)
	// UpdateLLMSettings 更新全局 LLM 与向量设置；改 timeout_seconds 热重载，改向量配置标记需重启。
	UpdateLLMSettings(ctx context.Context, by string, in entity.LLMSettingsUpdate) (*entity.LLMSettingsUpdateResult, error)

	// ── agents（P10-002）──
	// ListAgents 列出全部 Agent 聚合视图及当前运行态信息（单条 LEFT JOIN 查询）。
	ListAgents(ctx context.Context) (*entity.AgentList, error)
	// GetAgent 查询指定 Agent 聚合视图；不存在返回 ErrNotFound。
	GetAgent(ctx context.Context, name string) (*entity.AgentProfileView, error)
	// CreateAgent 新增非活跃 Agent（单事务建 agents + persona + agent_platform）。
	CreateAgent(ctx context.Context, by string, in entity.AgentProfile) (*entity.AgentProfileView, error)
	// UpdateAgent 一站式更新 Agent 配置、人设与平台绑定；同平台活跃实例自动热重载。
	UpdateAgent(ctx context.Context, by string, in entity.AgentProfile) (*entity.AgentMutationResult, error)
	// ActivateAgent 切换当前唯一生效 Agent；同平台即时热切换，跨平台清理定时计划并标记需重启。
	ActivateAgent(ctx context.Context, by, name string) (*entity.AgentMutationResult, error)
	// DeleteAgent 删除指定非活跃 Agent；当前生效 Agent 禁删返回 ConflictError。
	DeleteAgent(ctx context.Context, by, name string) error
}

// AgentRuntimeReloader 在管理端变更当前活跃 Agent 的模型、参数、工具或同平台切换 Agent 后，
// 原子重建并热替换运行态推理与组装组件（先验构造，失败不污染线上实例）。
type AgentRuntimeReloader interface {
	ReloadActiveAgent(ctx context.Context) error
}

// SessionWindowReader 是 Admin 对「内存上下文窗口只读」的最小依赖面（消费侧接口，
// 定义在 domain 层，P7-003）。*memory.MemoryService 实现了该接口；测试可注入假实现。
type SessionWindowReader interface {
	// GetWindow 返回会话窗口内消息（会话键：群聊=GroupID，私聊="private:"+UserID）；
	// 会话不存在返回空切片（非错误）。
	GetWindow(ctx context.Context, sessionID string) ([]entity.Message, error)
	// ListSessions 返回当前持有活跃窗口的全部会话键。
	ListSessions() []string
}

// GroupProfileInvalidator 是 Admin 对「群画像缓存失效」的最小依赖面（消费侧接口，
// 定义在 domain 层）。*memory.MemoryService 实现了该接口；测试可注入假实现断言失效被触发。
type GroupProfileInvalidator interface {
	InvalidateGroupProfile(groupID string)
}

// GroupConfigInvalidator 是 Admin 对「群配置缓存失效」的最小依赖面（消费侧接口，
// 定义在 domain 层，P6-003-2 / B-036）。*control.ControlService 实现了该接口；测试可注入假实现断言失效被触发。
type GroupConfigInvalidator interface {
	InvalidateGroupConfig(groupID string)
}

// SessionSummaryReader 是 Admin 对「会话摘要热链只读」的最小依赖面（消费侧接口，
// 定义在 domain 层）。*memory.MemoryService 实现了该接口（GetSummaries 转发 SummaryStore 内存热链）。
type SessionSummaryReader interface {
	// GetSummaries 返回会话摘要热链（旧→新）；会话不存在/归档为空返回空切片。
	GetSummaries(ctx context.Context, chatID string) []entity.Summary
}