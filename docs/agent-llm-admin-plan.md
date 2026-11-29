# PlumeBot 多智能体（Agent）管理、LLM 配置入库与一体化控制台计划书

> 状态：**计划书（已评审定案；P9-005、P10-001 已落地，P10-002～P10-003 待实现）**
> 日期：2026-11-28
> 关联文档：[architecture.md](architecture.md)、[roadmap.md](roadmap.md)、[qqbot-plan.md](qqbot-plan.md)、[admin-web-api-plan.md](admin-web-api-plan.md)、[auto-update-plan.md](auto-update-plan.md)、[CLAUDE.md](../CLAUDE.md)
> 本文档只做**架构、数据模型、热重载机制、HTTP 接口与前端交互设计**，不含业务代码实现。

---

## 1. 背景与设计目标

在完成 QQ 官方机器人接入底座（P9-001～P9-004）后，PlumeBot 的运行期配置仍分散在 `config.yaml` 与数据库两处：当前生效 Agent 固定取自 `cfg.Agent.Name`，LLM 模型条目/温度/启用工具依赖修改本地 YAML 并重启生效，OneBot 与 QQBot 连接凭证也尚未纳入 Web 控制台管理。为了实现管理后端的完整网页化闭环与多 Agent 动态管理，本计划书确立以下六项设计目标：

1. **支持新增、编辑、删除与切换当前生效 Agent**：解除当前生效 Agent 硬编码于 `config.yaml`（`cfg.Agent.Name`）的限制，在 SQLite 建立 `agents` 主表并通过部分唯一索引（`WHERE is_active = 1`）保证全局唯一生效 Agent。
2. **LLM 配置分层迁入数据库（`config.yaml` 退化为首启无感 Seed）**：拆分为全局模型端点池 `llm_models`、全局底座设置 `llm_settings`（含全库共享的 `embedding_model` 与 `recall_min_similarity`）以及 Agent 专属推理/工具/预算配置 `agents`，网页端可闭环管理模型与 Agent 参数，同时保留 `PLUMEBOT_APIKEY_<NAME大写>` 环境变量最高优先级覆盖（绝不回写 DB）。
3. **连接器平台配置全网页化**：新增 `platform_configs` 表管理 `onebot`（`self_id`、`ws_url`、`access_token`）与 `qqbot`（`app_id`、`client_secret`、`sandbox`）底层连接参数，天然兼容未来 `wechat` 扩展免改表；首启从 `config.yaml` 自动 Seed，保留 `PLUMEBOT_SELFID` / `PLUMEBOT_QQBOT_*` 环境变量覆盖与 API 掩码脱敏。
4. **零 N+1 查询浪费与存量 100% 零破坏**：对话收发热路径不查 `agents` / `agent_platform` / `llm_models`（0 次额外查库），`persona` 保持本地 SQLite WAL 微秒级点查；管理端读取采用按主键对齐的**单条 `LEFT JOIN` SQL** 一次取齐 `agents + persona + agent_platform`（耗时 < 0.05ms），100% 保留 `001`（`persona`）与 `007`（`agent_platform`）既有表约束及全部历史单测。
5. **同平台免重启热重载 + 跨平台一键优雅重启**：同平台下修改活跃 Agent 的模型/温度/工具/人设或切换同平台 Agent 经 `domain.AgentRuntimeReloader` **先验构造、原子替换、下一条消息即刻生效**；跨平台切换、修改平台连接凭证或修改全局向量模型返回 `restart_required: true`，配套 `POST /api/v1/system/restart` 一键优雅重启（复用 `restartCh` + `updater.ExecRestart`）。
6. **一体化前端控制台与视觉风格传承**：严格保持 **Angel White / Seraph Orrery（天球圣环）** 视觉美学与交互规范（零外部 UI 组件库），将原「人格」Tab 合并升级为一体化的 **「智能体与人格」** 工作台，并在「系统」分组新增 **「模型与平台」** 页面。

---

## 2. 范围边界

### 包含

- **平台连接配置入库与收官 API（`P9-005`）**：`008_platform_configs.sql` 迁移、`onebot`/`qqbot` 配置首启无感 Seed 与环境变量叠加、`cmd/bot` 启动期从 DB 读取平台连接配置、`/api/v1/platforms/configs` 脱敏读写、`/api/v1/agent-platforms` 绑定管理及 `POST /api/v1/system/restart` 一键优雅重启 API。
- **LLM 模型池与多 Agent 存储底座（`P10-001`）**：`009_agents_and_llm.sql` 迁移（`llm_models`、`llm_settings`、`agents` 及唯一活跃部分索引）、单条 `LEFT JOIN` 聚合查询、单事务写护栏（模型被引用禁删、活跃 Agent 禁删）、首启从 `config.yaml` 无损 Seed、CLI `--bind-platform` 适配活跃 Agent、`config.Validate` / `--check-config` 兼容。
- **LLM/Agent 管理 API 与热重载引擎（`P10-002`）**：`/api/v1/llm/models`、`/api/v1/llm/settings`（附带已注册工具清单 `available_tools`）、`/api/v1/agents`（含 `activate` 切换接口）；`domain.AgentRuntimeReloader` 与动态代理包装实现同平台改配置/切 Agent 免重启原子替换。
- **Vue 3 Angel White 前端升级（`P10-003`）**：将原 `PersonaTab.vue` 升级为一体化的「智能体与人格」页；新增「模型与平台」页（模型池、全局设置、`OneBot` / `QQ 官方机器人` 凭证配置）；接入全局需重启提示横幅与一键优雅重启 `/ping` 重连刷新闭环。

### 不包含（明确排除）

- **同一进程内同时并发拉起多个 Agent 连接多个 IM 账号**：当前运行模型仍为「多 Agent 存储配置、单 `is_active = 1` 活跃实例运行」，底层 `agents` + `agent_platform` + `persona` 表结构已直接预留未来多实例同时在线的演进能力。
- **通过管理 API 回写修改 `config.yaml` 磁盘文件**：全部运行期动态配置均以 SQLite 为唯一事实来源，`config.yaml` 仅承担首启 Seed 与静态服务配置（`admin` / `log` / `update` / `control` 全局默认），与 `.update_pending` AST 补全保持完全解耦。
- **在任何 API 响应、日志或报错中返回明文密钥**：`api_key`、`access_token`、`client_secret` 一律仅返布尔标记与脱敏掩码。

---

## 3. 总体架构、DDD 分层与查询性能专题说明

### 3.1 总体数据流与控制流

```mermaid
flowchart TB
    YAML["config.yaml (首启无感 Seed)"] -->|"首次空表导入原始值"| DB[("data/plumebot.db (platform_configs / llm_models / llm_settings / agents / persona / agent_platform)")]
    ENV["环境变量 (PLUMEBOT_APIKEY_* / PLUMEBOT_SELFID / PLUMEBOT_QQBOT_*)"] -->|"内存最高优先级覆盖 (不落库)"| Main["cmd/bot (启动装配 & RuntimeReloader & restartCh)"]
    DB <--> Main
    DB <--> AdminSvc["internal/service/admin (校验 / 脱敏 / 单事务编排 / 审计)"]
    AdminSvc -->|"domain.AgentRuntimeReloader"| Main
    AdminSvc -->|"domain.UpdateService.RequestRestart"| UpdateSvc["internal/service/update (互斥锁 & restartCh)"]
    UpdateSvc --> Main
    AdminSvc <-->|"domain.Admin 接口"| WebHandler["internal/handler/web (JWT + DTO 脱敏映射)"]
    WebHandler <-->|"HTTP /api/v1/*"| WebUI["web/ (Angel White Vue 3: 智能体与人格 / 模型与平台 / 重启横幅)"]
```

### 3.2 DDD 分层红线

严格遵守 [CLAUDE.md](../CLAUDE.md) §5 分层规则与 §7 代码规则：
- **`internal/domain/`**：零第三方库依赖；定义 `AgentRuntimeReloader` 消费侧接口、扩展 `domain.Admin` / `domain.Storage` / `domain.UpdateService`；纯实体（`PlatformConfig`、`LLMModel`、`LLMSettings`、`AgentConfigRecord`、`AgentProfile` 等）置于 `internal/domain/entity/`，**不携带任何 web json tag**。
- **`internal/service/admin/`**：不 import `infra/ai` 或 `infra/sqlite`；同平台热重载仅通过 `domain.AgentRuntimeReloader` 触发，重启仅通过 `domain.UpdateService.RequestRestart` 触发；所有密钥校验、掩码脱敏与引用检查集中在 `service/admin`。
- **`internal/handler/web/`**：仅依赖 `domain.Admin` 与 `domain.UpdateService` 接口；HTTP 入参/出参结构体定义于 `dto/request` 与 `dto/response`，在 web 边界完成 entity↔dto 转换与密钥脱敏字段组装。
- **`internal/infra/sqlite/`**：所有 DML 语句统一收口于 `queries.go` 包级 `const`；DDL 迁移置于 `migrations/008_platform_configs.sql` 与 `migrations/009_agents_and_llm.sql`，经 `//go:embed` 加载并在单事务内按版本执行。

### 3.3 专题：为什么保留 `persona` + `agent_platform` 并新增 `agents` 不会造成多次查询浪费

为了在不破坏 `001_initial_schema.sql`（`persona`）与 `007_agent_platform.sql`（`agent_platform`）既有结构及全部存量单测的前提下引入多 Agent 配置，系统在两条完全不同频次的访问路径上分别消除了额外查询开销：

1. **对话收发热路径（0 次额外查库）**：
   - `agents`（对话/视觉模型、温度、MaxTokens、工具开关、Prompt 预算）、`llm_models`、`llm_settings` 与 `agent_platform` **仅在程序启动及管理面保存/激活配置时读取并实例化**为内存对象（`EinoAgent`、`EinoSummarizer`、`EinoMediaDescriber`、`Connector`）。日常群聊/私聊消息处理链对这些表的 SQLite 查询次数为 **0**。
   - 对话组装时唯一现查的 `persona` 表（[builder.go](file:///D:/vscode/VsCodeWork/plumebot/internal/service/memory/builder.go#L189-L207)）走本地进程内 SQLite WAL 模式的唯一索引 `idx_persona_agent` 点查，单次仅耗时 **10～30 微秒（0.01～0.03ms）**，与一次外部 LLM 请求（1000～5000ms）相比可忽略不计，同时完整保留了「修改人设下一条消息即刻生效」的设计约定。
2. **管理后台读取路径（单条 `LEFT JOIN` 消除 N+1 查询）**：
   - 管理端查询全部智能体或单个智能体详情时，**严禁**在 Go 代码中先查 `agents` 再循环 N 次查 `persona` 与 `agent_platform`；
   - 由 `queries.go` 中的单条 `LEFT JOIN` SQL（按主键 `agents.name` = `persona.agent` = `agent_platform.agent` 精确关联）在 **1 次数据库查询内**一次性取出完整聚合视图 `entity.AgentProfile`（Agent 数量通常为个位数到数十个，索引关联耗时 **< 0.05ms**）。
   - 写操作（新建/修改/激活/删除 Agent）在单个 SQLite 事务内完成三表一致性写入，同时使 `007` 迁移中的非空 `CHECK` 约束与 [agent_platform_test.go](file:///D:/vscode/VsCodeWork/plumebot/internal/infra/sqlite/agent_platform_test.go) 等既有测试保持 100% 零回归。

---

## 4. 数据库 Schema、迁移与无感升级设计

### 4.1 `008_platform_configs.sql`（归属 `P9-005`）

采用按 `platform` 主键存储结构化 JSON 配置的方式，既保持 `onebot` 与 `qqbot` 各自独立字段演进的灵活性，又能在未来扩展 `wechat` 等新平台时免去修改表结构：

```sql
-- Migration: 008_platform_configs
-- 描述: IM 平台连接配置表（onebot / qqbot 等连接器参数全网页化管理）。
--       首启由 config.yaml 无感 Seed（环境变量覆盖值绝不落库）；运行期叠加环境变量生效。
CREATE TABLE IF NOT EXISTS platform_configs (
    platform    TEXT    PRIMARY KEY CHECK (length(trim(platform)) > 0),
    config_json TEXT    NOT NULL DEFAULT '{}',
    updated_at  INTEGER NOT NULL DEFAULT 0
);
```

- **领域纯结构体映射**（定义于 `internal/domain/entity/platform.go`，json 仅作存储持久化结构与内部编解码）：
  - `onebot`：`SelfID`、`WsURL`、`AccessToken`
  - `qqbot`：`AppID`、`ClientSecret`、`Sandbox`
- **Seed 与环境变量叠加规则**：
  - 主程序启动与管理面读取时，若 `platform_configs` 尚无对应平台行，自动用 `config.yaml` 中**未叠加环境变量的原始文件值**写入 `platform_configs`（保证 `PLUMEBOT_SELFID` / `PLUMEBOT_QQBOT_APPID` / `PLUMEBOT_QQBOT_SECRET` 绝不被固化进数据库）；
  - 构造连接器或返回就绪态时，以 DB 值作为基础配置，再叠加非空的环境变量（`PLUMEBOT_SELFID`、`PLUMEBOT_QQBOT_APPID`、`PLUMEBOT_QQBOT_SECRET`）覆盖内存态；并在管理视图中附带 `env_overridden` 标记提示用户某字段当前正受环境变量托管。

### 4.2 `009_agents_and_llm.sql`（归属 `P10-001`）

```sql
-- Migration: 009_agents_and_llm
-- 描述: 全局 LLM 模型端点池、全局 LLM/向量底座设置与多智能体主表。

CREATE TABLE IF NOT EXISTS llm_models (
    name        TEXT    PRIMARY KEY CHECK (length(trim(name)) > 0),
    provider    TEXT    NOT NULL DEFAULT 'openai',
    base_url    TEXT    NOT NULL DEFAULT '',
    api_key     TEXT    NOT NULL DEFAULT '',
    model       TEXT    NOT NULL CHECK (length(trim(model)) > 0),
    temperature REAL,                                       -- NULL 表示不传，使用模型默认
    max_tokens  INTEGER NOT NULL DEFAULT 0,                 -- <=0 表示不限
    updated_at  INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS llm_settings (
    id                    INTEGER PRIMARY KEY CHECK (id = 1),
    timeout_seconds       INTEGER NOT NULL DEFAULT 60,
    embedding_model       TEXT    NOT NULL DEFAULT '',      -- 引用 llm_models.name，空=关闭向量召回
    recall_min_similarity REAL    NOT NULL DEFAULT 0.45,
    updated_at            INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS agents (
    name                    TEXT    PRIMARY KEY CHECK (length(trim(name)) > 0),
    description             TEXT    NOT NULL DEFAULT '',
    is_active               INTEGER NOT NULL DEFAULT 0 CHECK (is_active IN (0, 1)),
    chat_model              TEXT    NOT NULL DEFAULT '',    -- 引用 llm_models.name（空=首条可用模型兜底）
    vision_model            TEXT    NOT NULL DEFAULT '',    -- 引用 llm_models.name（空=关闭图片描述）
    temperature             REAL,                           -- NULL=继承所选 chat_model 的 temperature
    max_tokens              INTEGER NOT NULL DEFAULT 0,     -- <=0=继承所选 chat_model 的 max_tokens
    tools_enabled           TEXT    NOT NULL DEFAULT '[]',  -- JSON 字符串数组（启用工具名）
    facts_per_member        INTEGER NOT NULL DEFAULT 3,
    jargon_cap              INTEGER NOT NULL DEFAULT 20,
    describe_recent_rounds  INTEGER NOT NULL DEFAULT 5,
    describe_per_turn_cap   INTEGER NOT NULL DEFAULT 10,
    created_at              INTEGER NOT NULL DEFAULT 0,
    updated_at              INTEGER NOT NULL DEFAULT 0
);

-- 强约束：全局至多存在一个 is_active = 1 的生效 Agent。
CREATE UNIQUE INDEX IF NOT EXISTS idx_agents_single_active
    ON agents(is_active) WHERE is_active = 1;
```

- **为什么 `embedding_model` 与 `recall_min_similarity` 放在全局 `llm_settings` 而非 `agents`**：
  - [recall_chunks.go](file:///D:/vscode/VsCodeWork/plumebot/internal/service/memory/recall_chunks.go) 的向量索引 `recall_vectors` 是全库共享并严格绑定单一 `ModelKey`（`provider + base_url + model + dimensions`）的。若将其挂在单个 Agent 名下，切换 Agent 时会导致历史向量空间不匹配或触发全库向量重建。收口到单行全局 `llm_settings` 既符合存储底层约束，也避免了用户在配置多 Agent 时反复填写向量模型。

### 4.3 单条 `LEFT JOIN` 聚合查询与单事务写护栏

- **单条聚合查询（无 N+1 查询）**：
  ```sql
  SELECT
      a.name, a.description, a.is_active,
      a.chat_model, a.vision_model, a.temperature, a.max_tokens, a.tools_enabled,
      a.facts_per_member, a.jargon_cap, a.describe_recent_rounds, a.describe_per_turn_cap,
      a.created_at, a.updated_at,
      COALESCE(p.name, a.name) AS display_name,
      COALESCE(p.system_prompt, '') AS system_prompt,
      COALESCE(ap.platform, 'onebot') AS platform,
      COALESCE(ap.active_platform, '') AS active_platform
  FROM agents a
  LEFT JOIN persona p ON p.agent = a.name
  LEFT JOIN agent_platform ap ON ap.agent = a.name
  ORDER BY a.is_active DESC, a.created_at ASC, a.name ASC;
  ```
- **单事务写护栏**：
  1. **创建 Agent（`CreateAgent`）**：单事务写入 `agents`、`persona`（同名展示名与初始 `system_prompt`）与 `agent_platform`（默认 `onebot` 或指定平台）；若目标 `name` 已存在返回 `entity.ErrConflict`。
  2. **切换活跃 Agent（`ActivateAgent`）**：单事务先查询当前生效 Agent 与目标 Agent；将全部 `is_active = 1` 置 `0`，再将目标 Agent 置 `is_active = 1`；若目标平台与当前实际生效运行平台（`active_platform`）不同，同事务清理 `plugin_schedules`。
  3. **删除 Agent（`DeleteAgent`）**：若目标 `is_active == 1` 返回 `entity.ErrConflict`（禁止删除当前生效 Agent）；否则单事务删除 `agents`、`persona`、`agent_platform` 对应行。
  4. **删除模型（`DeleteLLMModel`）**：单事务检查 `agents.chat_model`、`agents.vision_model` 与 `llm_settings.embedding_model` 是否存在引用；存在任何引用则返回 `entity.ErrConflict`（HTTP 409 / `4091`），并提示具体的引用方。

### 4.4 首启 Seed、CLI `--bind-platform` 与 `config.Validate` 兼容

1. **首启无感 Seed（`SeedFromConfig`）**：
   - 升级后首次启动检测到 `llm_models` / `llm_settings` / `agents` 为空时，单事务将 `config.yaml` 的原始未叠加 env 配置导入 DB：
     - 将 `cfg.LLM.Models` 导入 `llm_models`（**使用原始 YAML 中的 `api_key`，不写入环境变量 `PLUMEBOT_APIKEY_*` 覆盖值**）；
     - 将 `timeout_seconds` / `embedding_model` / `recall_min_similarity` 导入 `llm_settings`；
     - 将 `cfg.Agent` + `cfg.LLM.ChatModel`/`VisionModel`/`Prompt` + `cfg.Tools.Enabled` 导入 `agents` 并置 `is_active = 1`（同事务补齐 `persona` 与 `agent_platform`）。
   - **重要机制**：为避免把环境变量密钥固化入库，`pkg/config` 新增读取**原始未叠加环境变量配置**的辅助方法（或记录 `RawModels` / `RawPlatform`），专供首启 Seed 使用；运行期实例化模型与连接器前再叠加环境变量覆盖。
2. **CLI `--bind-platform` 适配活跃 Agent**：
   - [cli.go](file:///D:/vscode/VsCodeWork/plumebot/cmd/bot/cli.go) 的 `runBindPlatformCLI` 升级为优先从 SQLite 查询 `agents WHERE is_active = 1` 的当前生效 Agent 名；若尚无 `agents` 记录（全新库或未迁库），回退 `cfg.Agent.Name` / `DefaultAgentName`。
3. **`config.Validate` 与 `--check-config` 兼容**：
   - `pkg/config/validate.go` 中放宽纯静态校验：当 `config.yaml` 中配置了 `llm.models` 时照常校验 `chat_model` 与 `model` 非空；当用户选择将全部模型迁入 DB 后清空 `config.yaml` 的 `llm.models` 时，静态 `--check-config` 不阻断，将模型非空强校验交由启动期 DB 加载后的运行期装配阶段把关。同理 `bot.platform=qqbot` 时允许凭证仅存在 DB `platform_configs` 或环境变量中，不在静态 YAML 预检阶段误报拦截。

---

## 5. 运行时热重载引擎与一键优雅重启设计

### 5.1 动态可替换包装与 `domain.AgentRuntimeReloader`

为了遵守 `service/admin` 不得直接 `import internal/infra/ai` 的分层铁律，热重载通过消费侧接口解耦：

1. **接口定义（`internal/domain/admin.go`）**：
   ```go
   // AgentRuntimeReloader 在管理端变更当前活跃 Agent 的模型、参数、工具或同平台切换 Agent 后，
   // 原子重建并热替换运行态推理与组装组件（先验构造，失败不污染线上实例）。
   type AgentRuntimeReloader interface {
       ReloadActiveAgent(ctx context.Context) error
   }
   ```
2. **线程安全热替换句柄（`cmd/bot/runtime_reloader.go`）**：
   - **对话推理器与摘要器**：使用实现 `domain.Agent` 与 `domain.Summarizer` 的轻量并发安全代理（内部持 `atomic.Pointer` 或 `sync.RWMutex`），使 `EventService` / `AgentService` / `MemoryService` 持有的引用在运行期无缝切换到新构造的 `EinoAgent` 与 `EinoSummarizer`；
   - **图片描述器与组装配置（`MemoryService.UpdateAgentRuntime`）**：在 `service/memory` 暴露线程安全更新方法，原子更新 `agentName`、`BuilderConfig.Prompt`（`facts_per_member` / `jargon_cap` / `describe_recent_rounds` / `describe_per_turn_cap`）与 `describer`。若新旧视觉模型端点指纹（`provider + base_url + model + api_key + temperature + max_tokens + timeout`）未变化，**保留原 `EinoMediaDescriber` 实例以继续命中已有的图片 MD5 描述缓存**；若视觉模型清空则置 `nil` 关闭识图。
   - **工具配置协同**：支持每 Agent 独立 `tools_enabled` 列表，热重载时按当前活跃 Agent 的 `tools_enabled` 重新筛选 `ToolsRegistry`（保持全局 `ToolsRegistry` 只读注册一次，`MaxOutputChars` / `MaxTotalOutputChars` 沿用配置）。
3. **先验构建防雪崩**：
   - 热重载执行顺序：**从 DB 读取完整配置 → 叠加 `PLUMEBOT_APIKEY_*` 环境变量 → 先构建 `EinoAgent` / `EinoSummarizer` / `EinoMediaDescriber` → 全部成功后再原子替换内存指针**。若 API Key 非法、模型名为空或引用不存在，构建报错并直接透传给管理面返回错误，当前正在服务的线上 Agent 完全不受影响。

### 5.2 配置变更生效矩阵

| 变更操作 | 生效机制 | 返回 `restart_required` | 说明 |
|---|---|:---:|---|
| 编辑任意 Agent 的 `persona`（`system_prompt`） | 下一条消息即时生效 | `false` | `MemoryService.BuildMessages` 每次现查 `persona` 表 |
| 修改当前活跃 Agent 的对话/视觉模型、温度、MaxTokens、工具或 Prompt 预算 | **即时热重载**（免重启） | `false` | 触发 `AgentRuntimeReloader.ReloadActiveAgent` |
| 修改非活跃 Agent 的任意配置 | 仅落库 | `false` | 不影响当前运行实例 |
| 切换到绑定**相同运行平台**的另一个 Agent（`activate`） | **即时热重载**（免重启） | `false` | 原子替换 `EinoAgent` / `Summarizer` / `MemoryService.agentName` |
| 切换到绑定**不同运行平台**的 Agent（`activate`） | 落库 + 清理残留定时计划 | **`true`** | 需重启切换连接器（ZeroBot 无进程内安全二次启停接口） |
| 修改当前活跃 Agent 的绑定平台（跨平台） | 落库 + 清理残留定时计划 | **`true`** | 需重启生效 |
| 修改正被活跃 Agent 使用的模型条目（URL/Model/Key/温度等） | **即时热重载**（免重启） | `false` | 自动触发 `ReloadActiveAgent` |
| 修改全局 `llm_settings.timeout_seconds` | **即时热重载**（免重启） | `false` | 自动触发 `ReloadActiveAgent` |
| 修改全局 `llm_settings.embedding_model` / `recall_min_similarity` | 落库 | **`true`** | 涉及后台 `RecallIndexer` 与 `RecallService` 客户端重建，需重启 |
| 修改当前运行平台（或拟切换目标平台）的 `platform_configs` | 落库 | 当改当前运行平台时为 **`true`** | 需重启使连接器重连生效 |

### 5.3 一键优雅重启（`domain.UpdateService.RequestRestart`）

- 在 `internal/domain/updater.go` 为 `UpdateService` 增加：
  ```go
  RequestRestart(ctx context.Context, by string) error
  ```
- 在 `internal/service/update/service.go` 实现：
  1. 复用既有互斥锁 `s.mu` 检查当前是否有在线更新任务正在进行（`s.running == true`）；若正在更新，直接返回 `entity.ErrUpdateInProgress`（HTTP 409 / `4091`），严禁打断压缩包下载或文件替换。
  2. 抢占 `s.running = true`（或独立 `restarting` 互斥位）防止管理员连点重复触发，写入明确审计日志（`by`、来源 IP 经 `logger.From(ctx)`）；
  3. 在后台 goroutine 延迟 `s.restartDelay`（默认 `500ms`，确保 `HTTP 200` JSON 响应已完整刷回前端浏览器）后调用 `s.onRestart()`，向 `main.go` 的 `restartCh` 发送信号；
  4. `main.go` 收到信号后置 `shouldRestart = true` 并严格按既有逆序执行 `drainRuntime`（`web.Shutdown` → `pluginScheduler.Close` → `cancel(runCtx)` + `<-runDone` → `connector.Close` → `defer` 链路释放插件/召回索引/SQLite/日志），最终由 `updater.ExecRestart` 在 Windows（`CREATE_NEW_CONSOLE`）或 Linux（`syscall.Exec`）自动拉起新进程。

---

## 6. 管理后端 HTTP API 详细契约

全部接口挂载于 `/api/v1` 已鉴权路由组（`verifyAuth` 4011 + `apiLimiter` 429），统一遵循 `{ code, message, data }` 响应包络（`code: 0` 成功；`4001` 参数非法、`4011` 未认证、`4041` 不存在、`4091` 冲突/资源被引用/更新进行中）。

### 6.1 平台连接配置、平台绑定与优雅重启 API（`P9-005`）

| 方法与路径 | 说明 | 请求 / 响应要点 |
|---|---|---|
| `GET /api/v1/platforms/configs` | 列出全部平台连接配置视图 | 返回 `{ items: [PlatformConfigView] }`；含 `platform`、`ready: bool`、`missing_fields: []string`、`env_overridden: map[string]bool`、`updated_at`、`onebot`（`self_id`, `ws_url`, `access_token_set`, `access_token_masked`）、`qqbot`（`app_id`, `client_secret_set`, `client_secret_masked`, `sandbox`）。**绝不返回明文密钥**。 |
| `GET /api/v1/platforms/configs/:platform` | 查询单个平台连接配置 | 仅允许 `onebot` / `qqbot`（非法返回 `4001`）；返回单个 `PlatformConfigView`。 |
| `PUT /api/v1/platforms/configs/:platform` | 更新指定平台连接配置 | 入参按平台区分：`onebot` `{ self_id, ws_url, access_token, clear_access_token }`；`qqbot` `{ app_id, client_secret, clear_client_secret, sandbox }`。校验 `ws_url` 为合法 `ws://` 或 `wss://`；密钥字段留空时**保留库中已有值**，`clear_*=true` 时显式清空；落库记审计并返回 `{ config: PlatformConfigView, restart_required: bool }`。 |
| `GET /api/v1/agent-platforms` | 列出所有 Agent 平台绑定关系 | 返回 `{ items: [{ agent, platform, active_platform, updated_at }], supported_platforms: ["onebot", "qqbot"], platform_readiness: { onebot: bool, qqbot: bool } }`。 |
| `GET /api/v1/agent-platforms/:agent` | 查询指定 Agent 的平台绑定 | 不存在返回 HTTP 404 / `CodeNotFound(4041)`。 |
| `PUT /api/v1/agent-platforms/:agent` | 更新指定 Agent 的平台绑定 | 入参 `{ "platform": "qqbot" }`；校验 `agent` 非空与平台枚举合法；若目标平台与原绑定不同，先清理未执行 `plugin_schedules` 再写入 DB、记审计，返回 `{ agent, platform, active_platform, updated_at, cleared_schedules, restart_required: true }`。 |
| `POST /api/v1/system/restart` | 一键优雅重启服务 | 免入参（或空 `{}`）；正在在线更新时返回 HTTP 409 / `CodeConflict(4091)`；成功记审计并返回 `{ "restarting": true, "message": "服务正在优雅重启..." }`。 |

### 6.2 LLM 模型端点池与全局设置 API（`P10-002`）

| 方法与路径 | 说明 | 请求 / 响应要点 |
|---|---|---|
| `GET /api/v1/llm/models` | 列出全部模型端点 | 返回 `{ items: [LLMModelView] }`，每项包含 `name`, `provider`, `base_url`, `model`, `api_key_set`, `api_key_masked`, `env_overridden`, `temperature`, `max_tokens`, `updated_at`（`api_key` 严禁明文出参）。 |
| `POST /api/v1/llm/models` | 新增模型端点 | 入参 `{ name, provider, base_url, api_key, model, temperature, max_tokens }`；校验 `name` 与 `model` 非空、`provider` 为已支持值（空兜底 `openai`）；重名返回 `4091`。 |
| `PUT /api/v1/llm/models/:name` | 更新模型端点 | 入参同上并支持 `clear_api_key: bool`（留空保留原密钥，`clear_api_key: true` 清空）；若该模型正被当前活跃 Agent 的 `chat_model` 或 `vision_model` 使用，保存前先做热重载校验或原子回滚；返回 `{ model: LLMModelView, reloaded: bool, restart_required: bool }`。 |
| `DELETE /api/v1/llm/models/:name` | 删除模型端点 | 若正被任一 Agent 的 `chat_model` / `vision_model` 或全局 `embedding_model` 引用，拒绝删除并返回 HTTP 409 / `CodeConflict(4091)`；不存在返回 `4041`。 |
| `GET /api/v1/llm/settings` | 获取全局 LLM/向量设置与可用工具清单 | 返回 `{ timeout_seconds, embedding_model, recall_min_similarity, updated_at, available_tools: [...] }`。 |
| `PUT /api/v1/llm/settings` | 更新全局 LLM/向量设置 | 校验 `timeout_seconds > 0`、`recall_min_similarity` 在 `[-1, 1]`、非空 `embedding_model` 存在于 `llm_models`；改 `timeout_seconds` 自动热重载当前 Agent；改 `embedding_model` 或 `recall_min_similarity` 返回 `restart_required: true`。 |

### 6.3 智能体（Agent）管理 API（`P10-002`）

| 方法与路径 | 说明 | 请求 / 响应要点 |
|---|---|---|
| `GET /api/v1/agents` | 列出全部 Agent（单次 `LEFT JOIN` 聚合） | 返回 `{ items: [AgentProfileView], active_agent: "...", runtime_platform: "..." }`；每项含 `name`, `display_name`, `description`, `system_prompt`, `is_active`, `platform`, `active_platform`, `restart_pending`, `chat_model`, `vision_model`, `temperature`, `max_tokens`, `tools_enabled`, `prompt: { facts_per_member, jargon_cap, describe_recent_rounds, describe_per_turn_cap }`, `created_at`, `updated_at`。 |
| `GET /api/v1/agents/:name` | 查询单个 Agent 详情 | 不存在返回 `4041`。 |
| `POST /api/v1/agents` | 新增智能体 | 校验 `name` 非空不重复、`chat_model` 非空且存在于 `llm_models`、非空 `vision_model` 存在于 `llm_models`、`platform` 合法、`tools_enabled` 仅含已注册工具名；单事务建 `agents` + `persona` + `agent_platform`，返回最新 `AgentProfileView`。 |
| `PUT /api/v1/agents/:name` | 一站式更新智能体（配置 + 人设 + 平台绑定） | 单事务更新 `agents`、`persona` 与 `agent_platform`（若平台跨平台变更且目标为当前/待重启运行状态则清理 `plugin_schedules`）；若当前为 `is_active` Agent 且未跨平台，自动调用 `AgentRuntimeReloader.ReloadActiveAgent` 热生效；返回 `{ agent: AgentProfileView, reloaded: bool, cleared_schedules: int64, restart_required: bool }`。 |
| `PUT /api/v1/agents/:name/activate` | 切换为当前生效 Agent | 单事务置目标 `is_active = 1`；若目标绑定平台 == 当前进程实际运行平台，则调用 `ReloadActiveAgent` **即时热切换**（`restart_required: false`）；若绑定平台不同，则清理未执行 `plugin_schedules` 并返回 `restart_required: true`。 |
| `DELETE /api/v1/agents/:name` | 删除指定 Agent | 当前 `is_active == 1` 的 Agent 禁止删除（返回 `4091`）；其余级联清理三表关联行。 |

> **向后兼容说明**：既有的 `/api/v1/personas`（`GET`/`PUT`）接口继续保留，内部复用 `persona` 存储与校验逻辑，保证既有脚本与单测零回归。

---

## 7. Angel White 前端控制台设计（`P10-003`）

### 7.1 视觉规范与风格传承（严格保真）

- **100% 沿用既有 Angel White / Seraph Orrery（天球圣环）主题**：继续使用 [web/src/styles/main.css](file:///D:/vscode/VsCodeWork/plumebot/web/src/styles/main.css) 中的 CSS 变量（日/夜双相位 `--bg` / `--card` / `--ink` / `--acc` / `--gold` 等）、毛玻璃卡片 `.card`、双栏栅格 `.row`、指标概览 `.sys-grid` / `.sys-box`、表格容器 `.tbl-wrap`、状态胶囊及消息提示 `#app-msg`，**不引入任何外部 UI 框架或冲突样式系统**。
- **动态细节一致**：复用 `SplitTitle` 标题分段入场动画、羽毛粒子 `burst()` 点击反馈、注册至 `Ctrl+K` `OraclePalette` 神谕快捷搜索面板、遵守 `768px` 移动端单列/抽屉响应式断点。

### 7.2 侧栏导航与页面交互设计

对 [AppSidebar.vue](file:///D:/vscode/VsCodeWork/plumebot/web/src/components/AppSidebar.vue) 菜单分组做最小化、高内聚调整：

1. **「行为与灵魂 · `ANIMA`」→ 升级原「人格」Tab 为一体化的「智能体与人格」（`tab: 'persona'`, 标题 `智能体与人格`, 副标题 `ANIMA`）**：
   - **顶部智能体卡片矩阵**：展示全部 Agent 卡片/表格，直观标识 `当前生效` 圣环徽章、绑定平台（`OneBot` / `QQ 官方机器人`）与待重启标识；每行提供「设为当前」「编辑」「删除」（当前生效行禁用删除）。顶部提供「+ 新建智能体」快捷展开创建表单。
   - **底部一站式配置工作台**（按 4 个清晰分组收纳在一个视图内）：
     - ① **身份与灵魂人设**：`name`（新建可填，编辑只读）、`display_name`、能力描述 `description`、`system_prompt` 多行编辑器；
     - ② **模型与推理预算**：`chat_model` 下拉（来自 `/api/v1/llm/models`）、`vision_model` 下拉（可选「关闭图片描述」）、Agent 级可选 `temperature` / `max_tokens`（留空标注「继承模型默认」）、Prompt 注入预算（`facts_per_member` / `jargon_cap` / `describe_recent_rounds` / `describe_per_turn_cap`）；
     - ③ **AI 工具权限**：依据 `available_tools` 动态渲染可点选工具胶囊/复选开关（清晰标注 `recall_memory`、`group_*` 等工具说明）；
     - ④ **连接平台绑定**：单选 `OneBot (NapCat)` / `QQ 官方机器人`，实时显示目标平台凭证是否已配妥（未配妥时给出快捷跳转「模型与平台」配置链接，保存时若跨平台自动提示清理定时计划与需重启）。
2. **「系统 · `SYSTEMA`」→ 新增「模型与平台」（`tab: 'nexus'`, 标题 `模型与平台`, 拉丁铭文 `NEXUS`）**：
   - **卡片 1 · 模型端点池**：表格展示各模型条目（`name` / `provider` / `model` / `base_url` / 密钥状态徽章与 `ENV 托管` 标签），下方/抽屉内提供新增/编辑表单（`api_key` 密码输入框带「留空保持现有密钥」提示及「清空密钥」复选框）与删除操作（被引用时展示后端返回的友好冲突提示）。
   - **卡片 2 · 全局推理与向量召回**：配置 `timeout_seconds`、`embedding_model` 下拉（可选「仅本地关键词检索」）、`recall_min_similarity` 数值输入（提示修改向量配置需重启生效）。
   - **卡片 3 · IM 平台连接凭证**：双子卡片或标签切换分别编辑 `OneBot (NapCat)`（`self_id`、`ws_url`、`access_token` 掩码 + 清空选项）与 `QQ 官方机器人`（`app_id`、`client_secret` 掩码 + 清空选项、`sandbox` 沙箱模式开关），并标注环境变量覆盖状态与就绪状态。
3. **全局「需重启生效 → 立即优雅重启」提示条与 `SystemTab.vue` 重启入口**：
   - 抽出可复用的重启探测逻辑（复用 `SystemTab.vue` 既有的 `/ping` 轮询与重连刷新逻辑）：当任意操作（切换跨平台 Agent、更改平台绑定、修改平台凭证或向量模型）返回 `restart_required: true` 或存在 `restart_pending` 状态时，在内容区顶部展示柔和的提醒条（提示具体需重启原因）及 **「立即优雅重启」** 主按钮；
   - 点击后二次确认 → 调用 `POST /api/v1/system/restart` → 展示服务重启重连遮罩/状态条 → `/ping` 恢复响应后自动刷新页面数据并消除横幅。同时在 [SystemTab.vue](file:///D:/vscode/VsCodeWork/plumebot/web/src/components/tabs/SystemTab.vue) 的「当前版本」卡片补充手动「优雅重启服务」按钮。

---

## 8. 安全、隐私与可靠性护栏

1. **密钥零明文泄露**：`llm_models.api_key`、`onebot.access_token`、`qqbot.client_secret` 绝不出现在任何 `GET` / `POST` / `PUT` 响应报文、错误提示或日志中；响应体统一返回 `*_set: bool` 与脱敏掩码（长度 ≥ 8 保留前 3 后 4 位，短密钥仅显示 `****`）。
2. **环境变量防固化落库**：首启 Seed 与更新逻辑绝不将 `PLUMEBOT_APIKEY_*`、`PLUMEBOT_SELFID`、`PLUMEBOT_QQBOT_*` 的运行时覆盖值写入 SQLite；当环境变量存在时，仅在内存中覆盖生效，并在前端提示 `环境变量覆盖中`。
3. **热重载原子保护**：同平台改模型/参数/工具或切换同平台 Agent 时先构造新 `EinoAgent` / `Summarizer` / `MediaDescriber`，构造失败直接报错并保留原运行态，杜绝因误填模型导致 bot 瘫痪。
4. **跨平台定时计划与冲突防护**：跨平台切换绑定或切换跨平台活跃 Agent 时单事务清理 `plugin_schedules`；模型被引用时拒绝删除（`4091`）；活跃 Agent 禁止删除（`4091`）；在线更新进行中禁止并发重启（`4091`）。

---

## 9. 四阶段开发拆解与验收标准

严格执行 **分析 → 开发 → 测试 → 提交 commit → review** 流程，一次只落地一个边界清晰的任务：

1. **阶段 1（`P9-005` 扩充收官）**：**平台连接配置入库、平台绑定 API 与优雅重启 API**
   - 范围：`008_platform_configs.sql`、Seed 与环境变量叠加、`cmd/bot` 启动接线、`domain.UpdateService.RequestRestart`、`domain.Admin` 平台配置/绑定读写、`handler/web`（`/api/v1/platforms/configs`、`/api/v1/agent-platforms`、`POST /api/v1/system/restart`）与全套单测；`web/` 前端保持 0 改动。
2. **阶段 2（`P10-001`）**：**LLM 模型池与多 Agent 存储底座 + 首启无感迁移**
   - 范围：`009_agents_and_llm.sql`（`llm_models`、`llm_settings`、`agents` 与部分唯一索引）、单条 `LEFT JOIN` 查询、单事务 CRUD 与引用/活跃删改护栏、首启从原始 YAML 无损 Seed、`--bind-platform` 适配活跃 Agent、`config.Validate` 兼容及 `sqlite`/`config`/`cmd/bot` 单测。
3. **阶段 3（`P10-002`）**：**LLM 与多 Agent 管理 API + 同平台运行时热重载**
   - 范围：`domain.AgentRuntimeReloader` 与 `cmd/bot` 线程安全包装、`MemoryService.UpdateAgentRuntime`、`service/admin` 与 `handler/web`（`/api/v1/llm/models`、`/api/v1/llm/settings`、`/api/v1/agents` 含 `activate`）及全套 `httptest` + `-race` 单测。
4. **阶段 4（`P10-003`）**：**Angel White 前端控制台落地（智能体与人格 + 模型与平台 + 一键重启）**
   - 范围：升级 `PersonaTab.vue` 为「智能体与人格」、新增 `NexusTab.vue`（模型与平台）、更新 `App.vue` / `AppSidebar.vue` / `SystemTab.vue` / 重启提示横幅与 `/ping` 重连轮询；`npm run build` 验证、前后端联调验证与文档台账同步。

---

## 10. 决策记录表

| 项 | 决策主题 | 定案结论 |
|---|---|---|
| 1 | LLM 与 Agent 配置存储位置 | **迁入 SQLite 数据库**，分层为 `llm_models`（全局端点池）、`llm_settings`（全局超时/向量配置）与 `agents`（Agent 专属配置）；`config.yaml` 仅做首启无感 Seed，环境变量保留最高优先级覆盖且不落库 |
| 2 | 分表与查询性能 | 保留既有 `persona` 与 `agent_platform` 表（零破坏既有约束与单测）；热路径 0 额外查询（仅 `persona` 微秒级点查），管理面采用单条主键 `LEFT JOIN` SQL 一次性查齐，无 N+1 查询浪费 |
| 3 | 平台连接凭证管理 | **全网页化入库（`008_platform_configs.sql`）**，支持网页端配置 `OneBot` 与 `QQBot` 连接参数，密钥掩码脱敏、留空保留原值 |
| 4 | 重启控制体验 | 提供 `POST /api/v1/system/restart` 与前端 **「立即优雅重启」** 按钮（与在线更新互斥），同平台修改模型/参数/切换同平台 Agent **免重启热生效** |
| 5 | 前端页签组织与风格 | 将「人格」合并升级为一体化 **「智能体与人格」**，在「系统」下新增 **「模型与平台」**，100% 延续 Angel White / Seraph Orrery 视觉语言与交互体验 |
