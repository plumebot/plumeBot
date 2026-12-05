# PlumeBot 多平台连接器扩展与 QQ 官方机器人接入计划书

> 状态：**已落地（P9-001～P9-005 全部完成；后续多 Agent 与前端见 [agent-llm-admin-plan.md](agent-llm-admin-plan.md)）**
> 日期：2026-11-28
> 关联文档：[architecture.md](architecture.md)、[roadmap.md](roadmap.md)、[agent-llm-admin-plan.md](agent-llm-admin-plan.md)、[admin-web-api-plan.md](admin-web-api-plan.md)、[auto-update-plan.md](auto-update-plan.md)、[CLAUDE.md](../CLAUDE.md)
> 本文档只做**架构、协议转换、数据模型与接口设计**，不含业务代码实现。

---

## 1. 背景与设计目标

PlumeBot 当前通过 `internal/infra/onebot` 封装 ZeroBot v1.8.2，以 OneBot v11 正向 WebSocket 连接 NapCat 运行。为了解除对 NapCat 的强制依赖、原生接入腾讯 **QQ 官方机器人（OpenAPI v2 + WebSocket 长连接）**，并为未来平滑扩展**微信**等 IM 平台打好基础，本期规划遵循以下五个核心设计目标：

1. **解除 NapCat 强绑定**：在不破坏存量 NapCat（OneBot v11）用户任何配置与历史数据的前提下，原生支持 QQ 官方机器人，保持 PlumeBot 单二进制即开即用与在线自更新优势，不引入外部桥接网关进程（如 Satori / OneBot v12 转发服务）。
2. **一个 Agent 绑定一个平台**：在 SQLite 中建立独立的 `agent_platform` 关系表（按 `agent` 名称 1:1 绑定平台）。第九阶段收官 `P9-005` 扩展引入 `platform_configs` 表完成连接器配置入库与管理 API 闭环；前端「智能体与人格」及「模型与平台」一体化界面及多 Agent 动态管理顺延至紧接其后的第十阶段（见 [agent-llm-admin-plan.md](agent-llm-admin-plan.md)）。
3. **内部 100% 零感知（数据库 / 业务编排 / Prompt / AI 工具不受影响）**：
   - 不在内部业务与存储中拼接 `qqbot:` 字符串前缀，也不拆分主业务数据库；
   - 通过 `infra/qqbot` 边界的 **11 位纯数字透明映射（`800` 号段）** 与昵称提取，使内部流转的群号、用户 ID、Prompt 说话人标识（`[80000000002(昵称)]: 内容`）与 AI Tool 入参格式保持完全统一；
   - 腾讯官方协议所需的鉴权头、`msg_id`/`msg_seq` 被动回复参数与两步富媒体上传**仅在 `infra/qqbot` 发送瞬间拼装**，`service/`、`infra/ai/tools/`、`plumebot-sdk` 与 `web/` 保持 **0 行业务代码改动**。
4. **轻量自封装与可插拔易卸载**：
   - 不更换或全局重写 ZeroBot，将其“圈禁”在 `internal/infra/onebot` 内部；
   - 不引入 `tencent-connect/botgo` 等重型官方 SDK，复用标准库与 `go.mod` 既有的 `github.com/RomiChan/websocket` 轻量自封装 `internal/infra/qqbot/`；
   - 后续更新、替换或彻底移除任一平台，只需增删对应的 `internal/infra/<platform>/` 目录及 `cmd/bot` 中的 1 行注册代码，对主体零侵扰。
5. **面向未来微信同构演进**：沉淀统一的 `domain.Connector` 接口与互不冲突的 11 位号段规划（未来微信沿用 `810` 号段），一次抽象多平台复用。

---

## 2. 范围边界

### 本期包含

- **连接器抽象与注册表**：`internal/domain/connector.go` 定义 `domain.Connector` 接口；`cmd/bot` 维护按名实例化连接器的注册表，并在退出时经 `Connector.Close()` 优雅释放连接。
- **Agent 平台绑定存储**：`007_agent_platform.sql` 迁移、`entity.AgentPlatform`、`domain.Storage` 绑定读写与切换期定时计划全量清理方法（`DeleteAllPluginSchedules`）及 `internal/infra/sqlite/agent_platform.go` 实现。
- **`onebot` 无侵入薄包装**：新增 `internal/infra/onebot/connector.go`，以两阶段 `BindHandlers` 包装现有 `*onebot.Client` 实现 `domain.Connector`，对所有真实数字 QQ 号/群号零数值范围拦截（**既有 `onebot` 源码与单测文件 0 修改**）。
- **`internal/infra/qqbot/` 完整实现**：
  - 独立私有映射存储 `data/qqbot_idmap.db`（`openid ↔ 800xxxxxxxx` 11 位纯数字双向持久化映射）；
  - `getAppAccessToken` 凭证获取、单飞并发防护、提前 60s 自动续期与 `401` 失效重刷；
  - OpenAPI v2 轻量 REST 客户端（支持正式环境与沙箱环境切换）；
  - WebSocket Gateway 长连接状态机（`GET /gateway`、`op=10 Hello` 心跳、`op=2 Identify` 订阅 `1<<25`、`op=0 Dispatch` 异步非阻塞派发、`op=6 Resume` 断线重连、`op=7 Reconnect`、`op=9 Invalid Session` 退避重建、`ctx.Done()` Close 帧优雅退出）；
  - 入站单聊（`C2C_MESSAGE_CREATE`）与群聊（`GROUP_AT_MESSAGE_CREATE` / `GROUP_MESSAGE_CREATE`）消息转换（提取群名片/昵称、`@` 解析、图片附件提取）及群/好友通知事件转换；
  - 出站发送适配（仅在发送瞬间绑定原事件 `msg_id` + 原子递增 `msg_seq` 被动回复、主动推送、群聊纯文本不拼接 `<@openid>`、两步法富媒体图片上传、`未备案外链拦截` 点号转义重试）；
  - 群管动作与群成员列表读取（支持开关与角色护栏、显式权限报错与 fail-closed 降级）。
- **配置与运维工具**：`pkg/config` 扩展 `bot.platform` 与 `qqbot` 段（含环境变量覆盖、两阶段校验、更新后 AST 无损补全）；`cmd/bot/cli.go` 新增 `--bind-platform` 与 `--lookup-qqbot-id`。
- **管理后端接口（`P9-005` 扩充收官）**：`008_platform_configs.sql`（`onebot` / `qqbot` 连接配置入库、首启无感 Seed 与环境变量叠加）+ `cmd/bot` 启动读取接线；`domain.Admin` / `service/admin` / `handler/web` 增加 `/api/v1/platforms/configs`（凭证脱敏读写与就绪态检测）与 `/api/v1/agent-platforms`（平台绑定与跨平台清理 `plugin_schedules`）；`domain.UpdateService` / `service/update` / `handler/web` 增加 `POST /api/v1/system/restart` 一键优雅重启端点。

### 本期不包含（明确排除）

- **QQ 官方 Webhook（HTTPS 回调 + Ed25519 验签）接入**：本期仅支持免公网 IP/域名的 WebSocket 长连接模式。
- **前端界面改造与多 Agent/LLM 配置入库**：第九阶段内 `web/` 前端保持 0 修改；多 Agent 动态新增/激活、LLM 配置入库及 Angel White 前端控制面板（`P10-001`～`P10-003`）已独立规划为第十阶段，详见 [agent-llm-admin-plan.md](agent-llm-admin-plan.md)。
- **跨 NapCat 真实 QQ 号与官方 `openid` 的历史记忆自动合并**：因腾讯官方出于隐私保护绝不下发真实 QQ 号或群号，新旧平台账号记忆天然隔离、互不自动关联（详见 §5.4）。
- **QQ 频道（Guild / Channel）子频道接口**：聚焦 QQ 群聊 v2 与单聊 C2C v2，不引入旧版频道事件与接口。
- **微信连接器具体实现**：本期仅完成连接器抽象与 `810` 号段预留，不编写 `internal/infra/wechat/`。

---

## 3. 总体架构与 DDD 分层

严格遵守 [CLAUDE.md](../CLAUDE.md) §5 分层规则与 §7 代码规则（`domain` 零第三方依赖、`entity` 不带 web json tag、`service` 不 import `infra`、SQL DML 收归包级 `const`、`migrations/*.sql` 经 `//go:embed` 加载）。

### 3.1 依赖与数据流总图

```mermaid
flowchart TB
    Cfg["pkg/config (bot.platform + qqbot 段)"] --> Main["cmd/bot/main.go (连接器注册表 + 绑定解析)"]
    DB[("data/plumebot.db (agent_platform + 既有全部业务表)")] <--> Main
    Main -->|"platform = onebot"| OB["internal/infra/onebot (connector.go 薄包装 + ZeroBot OB11)"]
    Main -->|"platform = qqbot"| QB["internal/infra/qqbot (轻量 WS + OpenAPI v2)"]
    Main -.->|"未来扩展 platform = wechat"| WC["internal/infra/wechat (独立包, 即插即用)"]

    IDDB[("data/qqbot_idmap.db (infra/qqbot 私有 800 号段映射)")] <--> QB
    QQAPI["腾讯 QQ 开放平台 (Gateway WSS + OpenAPI v2)"] <--> QB

    OB -->|"entity.Message (真实 QQ 号)"| H["internal/handler (MessageHandler / NoticeHandler)"]
    QB -->|"entity.Message (800xxxxxxxx 透明映射)"| H
    H --> Svc["internal/service/* (event / memory / control / agent / plugin)"]
    Svc -->|"domain.Sender / GroupManager / GroupMemberReader"| QB
    Svc -->|"domain.Sender / GroupManager / GroupMemberReader"| OB
```

### 3.2 新增与改动模块清单

| 包 / 文件 | 改动性质 | 职责与分层约束 |
|---|---|---|
| `internal/domain/connector.go` | **新增** | 定义 `Connector` 接口（内嵌 `SessionContextProvider`），零第三方依赖 |
| `internal/domain/entity/platform.go` | **新增** | 定义 `AgentPlatform` 纯实体（无 json tag）及平台常量（`PlatformOneBot` / `PlatformQQBot`） |
| `internal/domain/storage.go` | **增量扩展** | 追加 `GetAgentPlatform`、`UpsertAgentPlatform`、`ListAgentPlatforms`、`DeleteAllPluginSchedules` |
| `internal/domain/admin.go` | **增量扩展** | `domain.Admin` 追加 `ListAgentPlatforms`、`GetAgentPlatform`、`SetAgentPlatform` |
| `internal/infra/sqlite/migrations/007_agent_platform.sql` | **新增迁移** | 创建 `agent_platform` 表 |
| `internal/infra/sqlite/migrations/008_platform_configs.sql` | **新增迁移（P9-005）** | 创建 `platform_configs` 表，持久化 `onebot` / `qqbot` 平台连接配置 |
| `internal/infra/sqlite/agent_platform.go` | **新增** | 实现 `agent_platform` 表 CRUD 与切换期 `plugin_schedules` 全量清理（DML 常量放入 `queries.go`） |
| `internal/infra/onebot/connector.go` | **新增** | 薄适配器，使 OneBot 满足 `domain.Connector`（支持 `BindHandlers` 两阶段绑定，既有 `onebot` 文件 0 修改） |
| `internal/infra/qqbot/` | **纯新增包** | 轻量自封装 QQ 官方机器人连接器（含私有 `idmap`、`token`、`openapi`、`ws`、`convert`、`sender`、`group_manager`、`group_member`） |
| `pkg/config/` | **增量扩展** | 新增 `BotConfig.Platform`、`QQBotConfig`、`PLUMEBOT_QQBOT_*` 环境变量覆盖、校验及 AST 补全键 |
| `cmd/bot/` | **增量改造** | 引入连接器注册表、按 `cfg.Agent.Name` 查/seed `agent_platform`、启动加载 `platform_configs`（叠加 env）、有序排空优雅关闭与 CLI 运维标志 |
| `internal/service/admin/` & `internal/service/update/` & `internal/handler/web/` | **增量扩展（P9-005）** | 增加 `/api/v1/platforms/configs`（脱敏读写）、`/api/v1/agent-platforms`（绑定更新）与 `POST /api/v1/system/restart`（更新互斥优雅重启） |

### 3.3 零改动受保护模块清单

以下模块与文件在本次扩展中**保持 0 行代码修改**，确保现有稳定性与单测零回归风险：

- `internal/service/event/`（中间件链、命令分发、出站清洗 `outbound.go`、定时调度 `schedule.go`）
- `internal/service/memory/`（上下文窗口、Prompt 组装 `builder.go`、三级压缩、混合 RAG 召回 `recall.go`）
- `internal/service/control/`（`mention` / `auto` 模式与五条状态规则）
- `internal/service/agent/`、`internal/service/plugin/`、`internal/service/log/`（`service/update` 仅在 `P9-005` 补充 `RequestRestart` 优雅重启入口，自更新下载与替换主逻辑零改动）
- `internal/infra/ai/` 及 `internal/infra/ai/tools/`（`store_fact` / `learn_jargon` / `forget_fact` / `recall_memory` / `group_*` 全部工具）
- `internal/infra/onebot/` 既有 6 个业务源码文件（`onebot.go` / `convert.go` / `sender.go` / `session_sender.go` / `group_manager.go` / `group_member.go`）及既有单测
- `internal/handler/message.go`、`internal/handler/notice.go`
- 远程依赖 `github.com/plumebot/plumebot-sdk`（`v0.2.0`）
- 前端工程 `web/` 全部 Vue 组件与静态资源

### 3.4 `domain.Connector` 接口契约

在 `internal/domain/connector.go` 中定义：

```go
package domain

import "context"

// Connector 抽象一个 IM 平台连接器实例（一个生效 Agent 绑定一个连接器）。
// 内嵌 SessionContextProvider，供 PluginScheduler 在无入站事件时构造主动发送上下文。
type Connector interface {
	SessionContextProvider

	// Platform 返回平台唯一标识（如 "onebot" | "qqbot"）。
	Platform() string

	// SelfID 返回注入业务层（EventService / MemoryService）的 bot 自身标识，
	// 用于窗口内 assistant 角色映射与 bot 回复 UserID 落库。
	SelfID() string

	// Run 启动连接器并阻塞运行事件循环，直到 ctx 被取消或遇到不可恢复的致命错误。
	Run(ctx context.Context) error

	// Close 幂等释放底层连接与私有资源（如 WebSocket 连接、私有 idmap 库等）。
	Close() error
}
```

- **两阶段无环装配（解耦 `SelfID()` 与 `Handler` 构造顺序）**：
  - 既有 `main.go` 中 `EventService` 构造依赖 `selfID`，`MessageHandler`/`NoticeHandler` 构造依赖 `EventService`，而底层连接器收发又依赖这两个 `Handler`；同时 `service/event`、`handler/*` 与 `onebot.go` 均保持 0 改动；
  - 因此连接器在 `cmd/bot` 侧采用**两阶段装配**：① 先按生效平台实例化连接器（`qqbot` 此时打开 `qqbot_idmap.db` 并固化 `("bot", app_id)` 映射，`onebot` 读取 `cfg.Bot.SelfID`），使 `connector.SelfID()` 立即可用；② 将 `connector.SelfID()` 注入 `event.NewEventService` 并构造 `MessageHandler`/`NoticeHandler`；③ 调用连接器的 `BindHandlers(msgHandler, noticeHandler)` 完成事件入口挂载（`onebot/connector.go` 在此步内部调用既有 `onebot.New`），随后构造并启动 `PluginScheduler` 与 `connector.Run(runCtx)`。
- **无竞态优雅关闭时序**：
  - `connector.Run(runCtx)` 在独立 goroutine 中运行并通过 `runDone` 通道汇合；
  - 收到退出或自更新重启信号后，严格按依赖逆序收敛：`web.Shutdown`（停管理面入口）→ `pluginScheduler.Close`（停定时主动触发，不再调用 `SessionContext`）→ `cancel(runCtx)` 并等待 `<-runDone`（`qqbot` 停止心跳、发出 WebSocket Close 帧并排空在途消息 Worker，确保无在途 LLM 落库或 `LookupOpenID` 调用；`onebot` 监听 `ctx.Done()` 直接释放等待，由进程退出回收 ZeroBot 后台循环）→ `connector.Close`（此时安全关闭私有 `qqbot_idmap.db`）→ `pluginSvc.Close` → `recallIndexer.Close` → `storageInfra.Close`（最后关闭主库 `plumebot.db`）→ `logger.Sync`。

---

## 4. Agent 平台绑定模型与数据库设计

### 4.1 `007_agent_platform.sql` 迁移设计

不修改 `001`～`006` 已有表，也不向 `persona`（人格模板表）混入连接层职责，参照 `persona` 按 `agent` 名称唯一绑定的设计，新建独立关系表（表级 `CHECK` 拦截空串/纯空白，平台枚举在应用层校验以便未来扩展新平台免改表）：

```sql
-- Migration: 007_agent_platform
-- 描述: Agent 与 IM 平台的 1:1 绑定关系表。当前单 Agent 按 cfg.Agent.Name 查询；
--       active_platform 记录最近一次成功启动生效的平台，用于兜底消除运行期切平台至重启间的定时计划竞态窗口；
--       未来支持多 Agent 时可直接按行遍历拉起各自绑定的平台连接器。
CREATE TABLE IF NOT EXISTS agent_platform (
    agent           TEXT    PRIMARY KEY CHECK (length(trim(agent)) > 0),                                    -- 绑定的 agent 名（如 "PlumeBot"）
    platform        TEXT    NOT NULL DEFAULT 'onebot' CHECK (length(trim(platform)) > 0),                   -- 目标绑定平台标识：'onebot' | 'qqbot'
    active_platform TEXT    NOT NULL DEFAULT '' CHECK (active_platform = '' OR length(trim(active_platform)) > 0), -- 最近一次成功启动生效的平台标识
    updated_at      INTEGER NOT NULL DEFAULT 0                                                              -- 最近更新时间戳（Unix 秒）
);
```

### 4.2 领域实体与 `Storage` 扩展

- **`internal/domain/entity/platform.go`**（纯结构、无 json tag）：

```go
package entity

const (
	PlatformOneBot = "onebot"
	PlatformQQBot  = "qqbot"
)

// AgentPlatform 表示一个 Agent 与 IM 平台的 1:1 绑定关系。
type AgentPlatform struct {
	Agent          string
	Platform       string
	ActivePlatform string
	UpdatedAt      int64
}

// AgentPlatformSwitch 描述一次单事务平台绑定切换的结果。
type AgentPlatformSwitch struct {
	Binding          AgentPlatform
	PrevPlatform     string
	HadRecord        bool
	Changed          bool
	ClearedSchedules int64
}
```

- **`internal/domain/storage.go`** 新增 6 个方法：
  - `GetAgentPlatform(ctx context.Context, agent string) (*entity.AgentPlatform, error)`（自动裁剪首尾空白；不存在返回 `entity.ErrNotFound`）
  - `UpsertAgentPlatform(ctx context.Context, binding entity.AgentPlatform) error`（裁剪首尾空白并强校验 `Agent` 与 `Platform` 非空；`ActivePlatform` 为空时不覆盖已有记录的 `active_platform`；`UpdatedAt <= 0` 自动填充当前 Unix 秒）
  - `SwitchAgentPlatform(ctx context.Context, agent, platform string) (entity.AgentPlatformSwitch, error)`（单事务读取原绑定、跨平台变更时清空未执行定时计划并写入目标 `platform`，保留原 `active_platform` 待下次启动核销；供 CLI 与管理后端共用）
  - `ActivateAgentPlatform(ctx context.Context, agent, platform string) (seeded bool, clearedSchedules int64, err error)`（连接器构造成功后单事务完成首次 seed，或在 `active_platform != platform` 时二次兜底清理运行期切换至重启窗口内新增的残留定时计划并更新 `active_platform`）
  - `ListAgentPlatforms(ctx context.Context) ([]entity.AgentPlatform, error)`
  - `DeleteAllPluginSchedules(ctx context.Context) (int64, error)`（清空全部未执行的 `plugin_schedules` 并返回清理条数）
- **SQL 收口规范**：`internal/infra/sqlite/agent_platform.go` 仅调用 `queries.go` 中的包级 `const`（`sqlGetAgentPlatform`、`sqlUpsertAgentPlatform`、`sqlSetActiveAgentPlatform`、`sqlListAgentPlatforms`、`sqlDeleteAllPluginSchedules`）。

### 4.3 启动期绑定解析、先验构造与激活核销规则

与 [main.go](file:///D:/vscode/VsCodeWork/plumebot/cmd/bot/main.go#L175-L200) 中 `persona` 表的 seed 策略对称，并增加**先构造校验、后单事务落库激活**与**重启二次核销**防线：

1. 确定当前 `agentName`：取 `strings.TrimSpace(cfg.Agent.Name)`，空则兜底 `config.DefaultAgentName`（`"PlumeBot"`）。
2. **第一阶段只读解析目标平台（`peekAgentPlatform`）**：调用 `storageInfra.GetAgentPlatform(ctx, agentName)`：
   - **返回 `entity.ErrNotFound`**（全新首次启动或老用户升级）：读取 `cfg.Bot.Platform` 作为目标平台（空值兜底 `"onebot"`，非法枚举报错），**此时不写库、不清理定时计划**；
   - **命中已有记录**：严格以数据库中的 `platform` 为唯一生效来源；若 `cfg.Bot.Platform` 非空且与 DB 记录不一致，记录 `Warn` 提示日志。
3. **第二阶段构造并挂载连接器（`wireEventAndConnector`）**：从 `ConnectorRegistry` 构造对应连接器；若平台未注册或连接器初始化失败，直接 `Fatal` 退出——因尚未写库，存量定时计划零误删且数据库不会被锁死在失败平台上。
4. **第三阶段单事务激活核销（`activateAgentPlatform` → `ActivateAgentPlatform`，早于 `PluginScheduler.Start`）**：
   - 无记录时自动写入 `(agent, platform, active_platform=platform)`（若目标非 `"onebot"` 则同事务清空历史定时计划；默认 `"onebot"` 完整保留存量计划，老用户升级 100% 零感知）；
   - 已有记录但 `active_platform` 与当前生效 `platform` 不同时（例如运行期通过 `--bind-platform` 或管理 API 切平台后、旧进程退出前又写入了新定时计划），同事务二次清空 `plugin_schedules` 并更新 `active_platform = platform`，彻底消除运行期切换的 TOCTOU 竞态窗口。

---

## 5. 透明身份映射与内部零感知机制（核心设计）

### 5.1 为什么不在内部加 `qqbot:` 前缀、也不拆分业务库

若将平台前缀（如 `qqbot:`）直接注入 `entity.Message.GroupID` / `UserID`：
1. `service/memory/recall.go` 中的 `isQQID`、`service/event/outbound.go` 中的 `isLikelyQQ` 以及远程模块 `plumebot-sdk` 中的 `@` 段校验都会因非纯数字而拒绝；
2. 模型在 Prompt 中会看到 `[qqbot:7A3B9C1D...]`，既额外消耗大量 Token，又极易在调用 `store_fact` / `group_mute` 等工具时漏写前缀或抄错 32 位十六进制串；
3. 会被迫改动数据库校验、Tool 入参补全逻辑与前端表单占位提示。

同样，拆分多套业务数据库会导致 `CompositeStorage` 的引入与管理后台跨库查询复杂化。**改为只在 `infra/qqbot` 进出边界做 11 位纯数字映射，内部继续使用唯一单库 `data/plumebot.db`，可将整个核心层侵入度降为 0。**

### 5.2 号段规划与同库零冲突证明

| 号段范围 | 位数 | 归属平台 | 冲突性说明 |
|---|---|---|---|
| 现网真实 QQ 号 / 群号 | 5 ～ 11 位 | `onebot`（NapCat 真实 QQ 号与群号） | 含传统 5～10 位号段及 NTQQ（底层 `uint64`）新开放的 `10...` 等低位 11 位号段；`onebot` 连接器**不做任何数值上限拦截**，所有真实账号零误伤 |
| `80000000001` ～ `80999999999` | 11 位 | `qqbot`（QQ 官方机器人） | 以 `800` 开头，单号段容量 10 亿个唯一 ID；满足 `outbound.go`（5～12 位）、`recall.go`（`<=20` 位正 `int64`）与 `plumebot-sdk`（5～12 位）全部既有校验 |
| `81000000001` ～ `81999999999` | 11 位 | 预留：`wechat`（未来微信连接器） | 未来将 `wxid_xxx`、`xxx@chatroom` 映射至此号段，同库永不与 `onebot`/`qqbot` 冲突 |
| `82000000001` ～ `89999999999` | 11 位 | 预留：其他 IM 平台 | 按 `10^9` 步长顺延分配 |

### 5.3 私有映射存储 `data/qqbot_idmap.db` 设计

映射表属于 `infra/qqbot` 内部传输层实现细节，**严禁污染主库 `plumebot.db` 与 `domain.Storage` 接口**。当且仅当启用 `qqbot` 时，在 `data/qqbot_idmap.db` 维护映射关系（移除 `qqbot` 时连同该文件一并删除即可）：

- **DDL（`internal/infra/qqbot/migrations/001_id_map.sql`，经 `//go:embed` 加载）**：

```sql
CREATE TABLE IF NOT EXISTS qqbot_id_map (
    short_id   INTEGER PRIMARY KEY AUTOINCREMENT,
    kind       TEXT    NOT NULL CHECK (kind IN ('group', 'user', 'bot')),
    openid     TEXT    NOT NULL,
    created_at INTEGER NOT NULL DEFAULT 0,
    UNIQUE(kind, openid)
);

-- 首次建表时初始化自增起点，使首条分配的 short_id 恒为 80000000001。
-- WHERE NOT EXISTS 保证已有数据时幂等跳过，不会回退序列号。
INSERT INTO sqlite_sequence (name, seq)
SELECT 'qqbot_id_map', 80000000000
WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'qqbot_id_map');
```

- **并发与缓存（`internal/infra/qqbot/idmap.go`）**：
  - 使用独立 `*sql.DB`（`?_busy_timeout=5000&_journal_mode=WAL`），所有 DML 常量集中于 `internal/infra/qqbot/queries.go`；
  - 内存维护双向缓存（`toShort map[idKey]string` + `toOpenID map[string]idRecord`）与 `sync.RWMutex`：
    - `ResolveOrCreate(kind, openid) (string, error)`：读锁命中直接返回；未命中加写锁双重检查后 `INSERT OR IGNORE` + 查询 `short_id`（利用 `UNIQUE(kind, openid)` 保证同一 `openid` 永不分配两个短号）；
    - `LookupOpenID(shortID string) (kind string, openid string, ok bool)`：反查内存缓存（未命中时兜底查一次库），用于发送与群管时还原真实 `openid`。
- **同源身份对齐策略**：
  - 群 ID：`kind = "group"`，`openid = group_openid`；
  - 群成员与单聊用户：`kind = "user"`，`openid = member_openid`（群聊）或 `user_openid`（C2C 单聊）；
  - Bot 自身：`kind = "bot"`，`openid = app_id`（用于生成稳定的 `SelfID()` 供 `EventService` 与 `MemoryService` 映射 `assistant` 角色）。

### 5.4 昵称保留、全链路透明流转与存量数据边界

```mermaid
sequenceDiagram
    participant QQ as 腾讯 QQ 官方网关/API
    participant QB as infra/qqbot (idmap + convert + sender)
    participant Core as service (event / memory / control / ai)
    participant DB as data/plumebot.db (现有单库)

    QQ->>QB: GROUP_AT_MESSAGE_CREATE (group_openid="9F3E...", member_openid="7A3B...", member_nickname="小明")
    QB->>QB: idmap 映射 → GroupID="80000000001", UserID="80000000002", SenderName="小明"
    QB->>Core: entity.Message{GroupID:"80000000001", UserID:"80000000002", SenderName:"小明", Mentioned:true}
    Core->>DB: 正常持久化到 messages (与 OneBot 结构完全一致)
    Core->>Core: BuildMessages 渲染为 "[80000000002(小明)]: 今天吃什么"
    Core->>Core: AI 调 store_fact(user_id="80000000002", fact="喜欢猫") → 无任何前缀差异
    Core->>QB: Sender.Send(Reply{At:"sender", Segments:[Text("我也喜欢猫")]})
    QB->>QB: 仅在发送瞬间绑定 msg_id + msg_seq + Authorization 头（平台被动回复自动 @ 触发者，不再拼接 <@7A3B...>）
    QB->>QQ: POST /v2/groups/9F3E.../messages
```

**关于“存量数据库已有真实 QQ 号，Bot 是否会不知道谁是谁”的明确边界说明**：
1. **在 `qqbot` 会话内绝对稳定可辨**：同一群与同一群成员经 `data/qqbot_idmap.db` 永久绑定为固定的 11 位数字（如 `80000000001` / `80000000002`），配合 `convert.go` 提取的昵称 `SenderName`，Bot 始终看到 `[80000000002(小明)]: ...`，其 `member_facts` 记忆、群黑话与对话窗口精确关联，群内绝不会认错人。
2. **与存量 NapCat（真实 QQ 号）会话物理隔离、绝不混杂**：由于腾讯官方基于隐私保护绝不下发真实 QQ 号和群号，任何系统都无法自动将 `7A3B...` 关联到历史库里的真实 QQ `123456`。`800...` 群在 `plumebot.db` 中作为独立 `group_id` 存储，老群的 `messages` / `member_facts` 不会被拉进新群上下文中，Bot 绝不会在同一个窗口内同时看到真实 QQ 号与 `800...` 号段；切换回 `onebot` 时老群记忆仍完好保留。
3. **跨群 `member_openid` 特性**：在腾讯官方 v2 接口中，同一 QQ 用户在不同群的 `member_openid` 可能不同，恰好与 PlumeBot 现有 `member_facts` 按 `(group_id, user_id)` 分群存储的设计（[architecture.md](architecture.md) §4.2）完全一致。

---

## 6. `config.yaml` 配置扩展、环境变量覆盖与按需补全

### 6.1 配置结构扩展（遵守 B-006 双处同步）

同步更新 `pkg/config/config.default.yaml` 与根 `config.yaml`：

```yaml
bot:
  name: PlumeBot
  self_id: ""              # OneBot 模式下 bot 自身 QQ 号；可用环境变量 PLUMEBOT_SELFID 覆盖
  platform: ""             # 首次无 DB 记录时的默认绑定平台（onebot | qqbot）；空 → onebot（已有 DB 记录时以 DB agent_platform 表为准）

onebot:
  ws_url: ws://127.0.0.1:3001   # NapCat「WebSocket 服务器」地址（正向 WS）
  access_token: ""              # NapCat 若设置了访问令牌则填写

qqbot:
  app_id: ""               # QQ 开放平台机器人 AppID；可用环境变量 PLUMEBOT_QQBOT_APPID 覆盖
  client_secret: ""        # QQ 开放平台机器人 AppSecret；可用环境变量 PLUMEBOT_QQBOT_SECRET 覆盖
  sandbox: false           # 是否接入官方沙箱环境（sandbox.api.sgroup.qq.com）
```

在 `pkg/config/config.go` 新增：
- 常量：`DefaultBotPlatform = "onebot"`、`EnvQQBotAppID = "PLUMEBOT_QQBOT_APPID"`、`EnvQQBotSecret = "PLUMEBOT_QQBOT_SECRET"`；
- 结构体：`BotConfig` 新增 `Platform string`；`Config` 新增 `QQBot QQBotConfig`（`AppID` / `ClientSecret` / `Sandbox`）。

### 6.2 环境变量覆盖与 AST 按需补全

1. **环境变量覆盖**（沿用 `CLAUDE.md` §6.6 敏感/机器字段专用原则，不做通用 env 绑定）：
   - `applyEnvOverrides` 中读取 `PLUMEBOT_QQBOT_APPID` 覆盖 `cfg.QQBot.AppID`，`PLUMEBOT_QQBOT_SECRET` 覆盖 `cfg.QQBot.ClientSecret`（非空生效，仅记录变量名日志，绝不打印值）。
2. **更新后首次启动按需无损补全**（对齐 [auto-update-plan.md](auto-update-plan.md) §5.3）：
   - 在 `pkg/config/update_migrate.go` 的 `requiredAfterUpdateKeys` 中追加：
     - `{"bot", "platform"}`
     - `{"qqbot", "app_id"}`
     - `{"qqbot", "client_secret"}`
     - `{"qqbot", "sandbox"}`
   - 仅当 `data/.update_pending` 存在时才用 `yaml.v3` AST 无损补充缺失键，保留所有原注释及 `onebot` 现有字段。

### 6.3 两阶段校验分离（保证存量 `--check-config` 零破坏）

1. **静态配置校验（`config.Validate`，供启动预检与 `--check-config` 只读干跑）**：
   - `bot.platform` 非空时仅允许 `"onebot"` 或 `"qqbot"`；
   - 若 `bot.platform == "qqbot"`，校验 `qqbot.app_id` 与 `qqbot.client_secret` 非空；
   - 若 `bot.platform` 为空或 `"onebot"`，允许 `qqbot` 段保持全空（存量 NapCat 用户零改动通过）。
2. **运行期强校验（`qqbot.New`）**：
   - 当主程序查询 DB `agent_platform` 决定启用 `qqbot`（例如通过 `--bind-platform qqbot` 切换后但尚未填密钥）时，`qqbot.New` 校验 `app_id` 与 `client_secret` 非空，缺失则给出明确中文错误提示引导配置 `qqbot.app_id`/`qqbot.client_secret` 或设置 `PLUMEBOT_QQBOT_APPID`/`PLUMEBOT_QQBOT_SECRET`。
3. **与 `P9-005` 平台配置入库衔接**：
   - `P9-005` 落地 `008_platform_configs.sql` 后，`config.yaml` 中的 `onebot`、`qqbot` 与 `bot.self_id` 退化为首次启动无感 Seed 来源（使用未叠加环境变量的原始文件值写入库）；运行期构造连接器时以 DB `platform_configs` 为基础配置再叠加 `PLUMEBOT_SELFID` / `PLUMEBOT_QQBOT_APPID` / `PLUMEBOT_QQBOT_SECRET` 环境变量覆盖（环境变量值绝不写回数据库），详见 [agent-llm-admin-plan.md](agent-llm-admin-plan.md) §4.1。

---

## 7. `internal/infra/qqbot/` 轻量自封装详细设计

### 7.1 包结构与零新增第三方依赖

```text
internal/infra/qqbot/
├── qqbot.go                  # Client 主体，实现 domain.Connector（Run / Close / SelfID / SessionContext）
├── idmap.go                  # 11 位数字（800xxxxxxxx）双向持久化映射与内存缓存
├── queries.go                # idmap SQL DML 包级 const（遵守代码规则 10）
├── migrations/
│   └── 001_id_map.sql        # //go:embed 加载的 idmap 建表与序列起点脚本
├── token.go                  # getAppAccessToken 凭证管理（单飞锁 + 提前 60s 续期）
├── openapi.go                # OpenAPI v2 轻量 HTTP 客户端（正式/沙箱端点 + 401 自动重试）
├── ws.go                     # WebSocket Gateway 状态机（Hello/Identify/Heartbeat/Resume/优雅关闭）
├── convert.go                # 官方事件 → entity.Message / entity.Event（含昵称提取与 @ 解析）
├── sender.go                 # 被动回复（msg_id + msg_seq）/ 主动发送 / 两步传图 / 外链拦截重试
├── group_manager.go          # domain.GroupManager 实现（开关/角色护栏/权限降级）
├── group_member.go           # domain.GroupMemberReader 实现（成员列表分页与 fail-closed 降级）
└── *_test.go                 # 全本地 mock 测试（httptest + 本地 WS 服务端 + 临时目录 SQLite）
```

> **依赖约束**：完全复用 Go 标准库（`net/http`、`encoding/json`、`bytes`、`regexp`、`context`）、`modernc.org/sqlite` 与仓库 `go.mod` 中既有的 `github.com/RomiChan/websocket`，不引入 `tencent-connect/botgo` 或其他外部框架。

### 7.2 凭证管理（`token.go`）

- **获取接口**：`POST https://bots.qq.com/app/getAppAccessToken`，JSON 请求体 `{"appId": "<app_id>", "clientSecret": "<client_secret>"}`。
- **响应兼容**：官方响应中的 `expires_in` 字段在不同网关/版本下可能为数字（`7200`）或字符串（`"7200"`），解析时兼容 `json.Number` / 自定义字符串数字反序列化。
- **并发与续期**：
  - 使用 `sync.Mutex` + 单飞控制，避免高并发出站时同时触发多次刷新请求；
  - 记录 `expiresAt = now + expires_in - 60s`（提前 60 秒视为过期）；
  - 当业务接口返回 HTTP `401` 时，由 `openapi.go` 调用 `Invalidate(failedToken)`（仅当缓存中的 token 仍等于失效 token 时才清空，防并发误清）并自动重刷重试 1 次；
  - **安全纪律**（架构 §17.5）：`client_secret` 与 `access_token` 严禁出现在任何级别日志与报错文本中。

### 7.3 REST v2 客户端（`openapi.go`）

- **环境地址**：
  - 正式环境：`https://api.sgroup.qq.com`
  - 沙箱环境（`sandbox: true`）：`https://sandbox.api.sgroup.qq.com`
- **统一请求头**：
  - `Authorization: QQBot <access_token>`
  - `X-Union-Appid: <app_id>`
  - `Content-Type: application/json`
- **错误处理**：定义结构化 `APIError{StatusCode int, Code int, Message string, TraceID string}`（解析响应体 `code`、`message`、`err_code` 与响应头 `X-Tps-trace-id`），供发送层（外链风控重试）与群管/成员查询层（识别无权限错误码 `11253` 等）精确判断。

### 7.4 WebSocket Gateway 状态机（`ws.go`）

1. **获取接入点**：调用 `GET /gateway` 获取官方下发的 WSS URL。
2. **协议 OpCode 处理矩阵**：

| OpCode | 名称 | 方向 | 处理策略 |
|---|---|---|---|
| `10` | `Hello` | 下行 | 读取 `d.heartbeat_interval`（ms），启动独立心跳 ticker 发送 `op=1` |
| `2` | `Identify` | 上行 | 首次连接成功或无效会话后发送：`token: "QQBot <access_token>"`、`intents: IntentGroupAndC2C (1 << 25)`、`shard: [0, 1]`、`properties` |
| `0` | `Dispatch` | 下行 | 更新原子序列号 `lastSeq`（若为 `READY` 事件额外原子记录 `session_id` 与网关机器人标识 `d.user.id`），**非阻塞投递到工作协程** |
| `1` | `Heartbeat` | 双向 | 定时携带当前 `lastSeq`（未收包时传 `null`）发送；若服务端主动下发 `op=1` 立即回心跳 |
| `11` | `Heartbeat ACK` | 下行 | 记录最近一次 ACK 时间；若连续两个心跳周期未收到 ACK，主动断开触发重连 |
| `6` | `Resume` | 上行 | 断线重连且持有有效 `session_id` 时优先发送，携带 `token`、`session_id`、`seq` 补发遗漏事件 |
| `7` | `Reconnect` | 下行 | 服务端要求重连：立即关闭当前连接并在短延迟后以 `Resume` 模式重连 |
| `9` | `Invalid Session` | 下行 | 会话无效：清空 `session_id` 与 `lastSeq`，按指数退避（1s → 2s → 4s … 上限 30s）后重新 `Identify` |

3. **异步派发与防心跳饿死（关键可靠性保障）**：
   - LLM 推理、图片视觉描述与工具多轮调用耗时可达数秒至数十秒；
   - **严禁在 WS 读循环中同步执行 `MessageHandler.Handle`**，否则会阻塞 `op=11` / `op=7` 读取并触发网关超时断线；
   - 读循环仅做 JSON 解包、更新 `lastSeq` 后即投递到有界并发工作池/goroutine 异步执行（同一群/私聊的消息串行与顺序性由 `service/memory` 和 `service/control` 既有的 per-session `sync.Mutex` 保障）。
4. **优雅关闭**：监听 `ctx.Done()` 后停止心跳、发送 WebSocket Close 帧（`1000 NormalClosure`）并等待在途工作协程收敛（受控超时）后退出 `Run`；私有 `qqbot_idmap.db` 保持可用直至 `Run` 完全返回后再由 `Connector.Close()` 幂等关闭，杜绝在途任务访问已关闭数据库。

### 7.5 入站事件转换（`convert.go`）

1. **消息事件覆盖**：
   - `GROUP_AT_MESSAGE_CREATE`：`MessageType = "group"`，`Mentioned = true`（默认群 `@` 触发）；
   - `GROUP_MESSAGE_CREATE`：`MessageType = "group"`，当群已开通“获取群内全部消息”权限时触发；若正文 `<@!...>` 命中机器人自身（**同时匹配 `cfg.QQBot.AppID` 与 `READY` 事件记录的 `d.user.id`**）则 `Mentioned = true`，否则 `false`（未开通全量权限时平台不推送本事件，`auto` 模式自然退化为被 `@` 才响应，**`service/control` 零修改**）；
   - `C2C_MESSAGE_CREATE`：`MessageType = "private"`，`GroupID = ""`，`Mentioned = true`。
2. **ID 映射与昵称提取**：
   - `MessageID`：对官方 `d.id` 原值做合法非空校验（`qqbot` 原始消息 ID 为字符串如 `ROBOT1.0_...`，直接作为 `entity.Message.MessageID` 持久化，全局唯一且不与 OneBot 冲突）；若极端情况为空则按时间戳+摘要合成唯一 ID；
   - `GroupID`（群聊）：`idmap.ResolveOrCreate("group", d.GroupOpenID)` → `"800..."`；
   - `UserID`：`idmap.ResolveOrCreate("user", authorOpenID)`（群聊取 `author.member_openid`，缺失回退 `author.id`；单聊取 `author.user_openid`，缺失回退 `author.id`）→ `"800..."`；
   - `SenderName`：按 `author.member_nickname`（群名片）优先，空则回落 `author.username`（基础昵称）；`service/memory/builder.go` 自动渲染为 `[80000000002(小明)]: ...`。
3. **正文与附件转换**：
   - **前导空格剥离**：官方 `@机器人` 后文本常带一个前导空格（如 `" /help"` 或 `" 你好"`），转换前裁掉首段因剥离 `@bot` 产生的单个/前导空白，保证 `/help` 等插件命令路由与 `short_message_chars` 字数统计与 OneBot 一致；
   - **`@` 段落解析**：正则匹配正文中的 `<@!?([A-Za-z0-9_-]+)>`，若目标 ID 等于 `cfg.QQBot.AppID` 或 `READY` 下发的 `d.user.id`（兼容网关机器人平台 ID 与 `app_id` 不一致的情况），则视为 bot 自身剥离并置 `Mentioned = true`，避免将 bot 自身误映射为普通群成员；其余目标通过 `idmap.ResolveOrCreate("user", targetOpenID)` 映射为 `PartTypeAt{Text: "[@800...]"}`；
   - **图片与媒体附件**：遍历 `d.Attachments`，将 `content_type` 以 `image/` 开头的附件提取 `url`（若以 `//` 开头自动补全 `https:`）转为 `entity.ContentPart{Type: PartTypeImage, URL: url}`，直接交由现有 `EinoMediaDescriber`（B-049 已具备拉图算内容 MD5 缓存能力）；其余音视频/文件附件分别映射为 `PartTypeAudio` / `PartTypeVideo` / `PartTypeFile`；
   - **时间戳**：优先解析 `d.Timestamp`（RFC3339）为 Unix 秒，缺失或解析失败时回落 `time.Now().Unix()`。
   - **限流/敏感词固定文案兜底**：连接器事件派发层对 `MessageHandler.Handle` 返回的 `entity.ErrRateLimited` 与 `entity.ErrSensitiveWord` 识别后经当次事件的 `qqBotSender` 回复固定提示文案（与 `onebot` 行为对齐且不修改 `onebot.go`）。
4. **通知事件映射**：
   - `GROUP_ADD_ROBOT`、`GROUP_DEL_ROBOT`、`FRIEND_ADD`、`FRIEND_DEL`、`C2C_MSG_REJECT`、`C2C_MSG_RECEIVE`、`GROUP_MSG_REJECT`、`GROUP_MSG_RECEIVE` 映射为 `entity.Event{Type: entity.EventNotice, SubType: t, ...}` 并经 `idmap` 转换 ID 后交给 `NoticeHandler`。

### 7.6 出站发送适配（`sender.go`，仅在发送瞬间拼装官方协议）

1. **两种发送实例**：
   - **事件级被动回复（`qqBotSender`）**：每个入站消息闭包构造独立实例，持有入站 `group_openid`/`user_openid`、入站原始 `msg_id` 与原子递增计数器 `msgSeq atomic.Int32`（`1, 2, 3...`），**同时覆盖 Agent 回复、插件命令回复以及限流/敏感词固定文案回复**（均合规消耗被动回复额度，有效期 60 分钟，单消息最多 5 次、群管权限下 50 次）；
   - **会话级主动推送（`SessionContext` → `qqSessionSender`）**：用于 `PluginScheduler` 定时计划到期回调，无 `msg_id`，经 `idmap.LookupOpenID` 反查目标 `openid` 发送主动消息。**跨平台清理与防误发**：平台绑定切换时（`--bind-platform`、管理 API `PUT` 或升级首启切非 `onebot`）统一调用 `DeleteAllPluginSchedules` 清空未执行的残留计划，使 `onebot` 无需做任何数字号段猜测拦截（避免未来新号段/靓号被误拦）；同时 `qqbot` 侧 `LookupOpenID` 未命中仍拒绝发送并记 `Warn` 作纵深兜底。
2. **`@` 段落处理（防止群聊纯文本原样泄露 `<@openid>`）**：
   - QQ 官方群聊纯文本接口（`msg_type=0`）不解析正文中的 `<@openid>` 标签，会将其原样展示给用户；携带 `msg_id` 被动回复时平台已自动 `@` 触发者；
   - 因此群聊纯文本下不再向正文拼接 `<@openid>`：被动回复的 `Reply.At == "sender"` 静默交由平台侧处理，非被动或自定义 `Reply.At` 以及 `SegmentKindAt` 直接忽略并记录 `Warn` 日志（绝不泄露原始 `openid` 或内部 `800...` 短号）；
   - 单聊继续忽略消息级 `Reply.At`，`SegmentKindAt` 降级为 `@<uid>` 纯文本（限制最多 30 个并去重）。
3. **两步法富媒体图片发送**：
   - 遇 `SegmentKindImage` 时，先准备上传参数：
     - `ImageSourceURL`：传 `url`（若外链不可用可预留回退拉取）；
     - `ImageSourcePath`：读取本地文件并 base64 编码传 `file_data`；
     - `ImageSourceBase64`：直接传 `file_data`；
   - 调用 `POST /v2/groups/{group_openid}/files` 或 `POST /v2/users/{user_openid}/files`（`file_type: 1`, `srv_send_msg: false`）获取 `file_info`；
   - 再调用 `POST /v2/.../messages` 发送 `msg_type: 7`、`media: {file_info}`（同条首段文本可一并作为 `content` 发送），按 `msg_seq` 顺序递发送出。
4. **未备案外链风控拦截自动重试**：
   - 腾讯官方机器人默认禁止在纯文本中发送未在后台配置备案的 HTTP/HTTPS URL（接口返回风控拦截错误码，常见如 `304023`/`304024` 或报错提示含 URL/链接限制）；
   - 发送纯文本遇到该类错误时，自动对正文中的 `http://` / `https://` 链接域名点号进行轻量脱敏（如替换为 `．` 或插入零宽空格）并递增 `msg_seq` 重试 1 次，记 `Debug`/`Warn` 日志，避免 AI 正常回复因顺口附带链接而彻底失声。

### 7.7 群管理与群成员查询（`group_manager.go` & `group_member.go`）

- **`group_manager.go`（`domain.GroupManager` 实现）**：
  1. **护栏 1（群聊守卫 + per-group 开关）**：非群聊拒绝；查 `store.GetGroupConfig(groupID)`（使用映射后的 `800...` `GroupID`，与控制面完全对齐），`GroupMgmtEnabled == 0` 拒绝；
  2. **护栏 2（触发者角色校验）**：优先读取入站事件携带的 `author.member_role`（`owner`/`admin`）；若缺失则尝试调 `GET /v2/groups/{group_openid}/members/{member_openid}` 查询（白名单受限失败时按 fail-closed 拒绝）；
  3. **护栏 3（目标用户还原与官方动作映射）**：
     - `GroupOpSetCard`：QQ 官方开放平台不提供修改他人群名片接口，直接返回明确中文错误（`"QQ 官方机器人不支持修改成员群名片"`）；
     - `GroupOpMute` / `GroupOpUnmute` / `GroupOpKick`：经 `idmap.LookupOpenID` 还原目标 `member_openid`，校验禁言时长（>0 且钳制 ≤30 天）后调用对应官方 v2 群管接口；若因官方应用未获白名单权限（如错误码 `11253`）或机器人非群管而报错，统一记 `Warn` 审计日志并将清晰原因返回给 AI 工具。
- **`group_member.go`（`domain.GroupMemberReader` 实现）**：
  - 群聊事件注入 `qqGroupMemberReader`，调用 `GET /v2/groups/{group_openid}/members`（按 `cursor` 分页拉取，每次至多 30 条，设置整体 3s 超时与分页安全上限），将每个 `member_openid` 经 `idmap.ResolveOrCreate("user", ...)` 转为 `800...` 切片返回；
  - 若当前应用无该高阶接口权限（`11253`）或接口报错，直接返回 error——`service/memory/recall.go` 既有 `resolveScope` 逻辑会自动 **fail-closed 降级为仅检索本群历史并标记 `partial`**，零改动闭环。

---

## 8. CLI 运维与管理后端预留 API 设计

### 8.1 CLI 子命令扩展（`cmd/bot/cli.go`）

| CLI 标志 | 作用 | 行为与约束 |
|---|---|---|
| `--bind-platform <onebot\|qqbot>` | 命令行切换当前 Agent 绑定平台 | 读取 `config.yaml` 获取 `agent.name`（空兜底 `PlumeBot`），打开 `data/plumebot.db`；若目标平台与当前生效平台不同（含无记录且目标非 `onebot`），先调用 `DeleteAllPluginSchedules` 清理未执行的跨平台定时计划再更新 `agent_platform`（同平台重复绑定不清理），输出变更与清理条数后 `exit 0`（提示重启生效） |
| `--lookup-qqbot-id <800...\|openid>` | 双向反查映射记录（排障只读） | 只读打开 `data/qqbot_idmap.db`（库不存在提示无记录），支持输入 `800...` 查 `kind + openid`，或输入 `openid` 查全部匹配 `kind + short_id` |

### 8.2 管理后端 API 设计（`P9-005` 扩充收官：`handler/web` + `service/admin` + `service/update`）

挂载在现有 JWT 鉴权组 `authed`（`/api/v1`）下，复用 `apiLimiter` 与审计日志，第九阶段内前端 `web/` 保持 0 修改（前端控制台在第十阶段 `P10-003` 统一对接）：

| 方法与路径 | 说明 | 请求 / 响应要点 |
|---|---|---|
| `GET /api/v1/platforms/configs` | 列出所有支持平台的连接配置视图 | 返回 `{ items: [PlatformConfigView] }`；`onebot.access_token` 与 `qqbot.client_secret` 仅返回 `*_set` 布尔标识与脱敏掩码（绝不明文回显），并附带 `env_overridden`、`ready: bool` 与 `missing_fields` |
| `GET /api/v1/platforms/configs/:platform` | 查询指定平台连接配置 | 仅支持 `onebot` / `qqbot`（非法返回 400 / `CodeBadRequest(4001)`） |
| `PUT /api/v1/platforms/configs/:platform` | 更新指定平台连接配置 | 校验格式（如 `onebot.ws_url` 为合法 `ws://` / `wss://`）；密钥字段留空时保留库中已有密钥，`clear_*=true` 时显式清空；落库记审计日志并返回 `{ config: PlatformConfigView, restart_required: bool }` |
| `GET /api/v1/agent-platforms` | 列出所有 Agent 平台绑定关系 | 返回 `{ items: [{ agent, platform, active_platform, updated_at }], supported_platforms: ["onebot", "qqbot"], platform_readiness: { onebot: bool, qqbot: bool } }` |
| `GET /api/v1/agent-platforms/:agent` | 查询指定 Agent 的平台绑定 | 不存在返回 HTTP 404 / `CodeNotFound(4041)` |
| `PUT /api/v1/agent-platforms/:agent` | 更新（或创建）指定 Agent 的平台绑定 | 入参 `{ "platform": "qqbot" }`；校验 `agent` 非空与 `platform` 枚举合法（非法返回 400 / `CodeBadRequest(4001)`）；当目标平台与原绑定平台不同时先调用 `DeleteAllPluginSchedules` 清理未执行定时计划，再写入 DB、记审计日志并返回 `{ agent, platform, active_platform, updated_at, cleared_schedules, restart_required: true }` |
| `POST /api/v1/system/restart` | 一键优雅重启服务 | 与在线自更新任务互斥（更新中返回 HTTP 409 / `CodeConflict(4091)`）；记审计日志并延迟 ~500ms 触发 `restartCh` 走 `drainRuntime` + `updater.ExecRestart` 优雅重启，返回 `{ restarting: true, message }` |

---

## 9. 安全、隐私与可靠性考虑

1. **凭证零泄露**：`qqbot.client_secret`、`access_token`、`PLUMEBOT_QQBOT_SECRET` 严禁写入任何级别日志文件、HTTP 错误返回或管理 API 响应。
2. **跨平台定时任务清理（零号段误拦）**：平台绑定发生切换时统一调用 `DeleteAllPluginSchedules` 清空未执行的 `plugin_schedules`（先清理成功再更新绑定，幂等安全），`onebot` 连接器不做任何数字范围黑名单拦截，彻底杜绝未来 11/12 位真实 QQ 号或靓号被误杀；同时 `qqbot` 侧 `idmap.LookupOpenID` 未命中仍报错拒绝作为纵深防线。
3. **WS 心跳保护与无竞态退出**：Dispatch 事件一律异步投递工作协程，禁止在 WebSocket 读取循环内阻塞等待 LLM 响应；退出时先停 `PluginScheduler`、再等 `Run` 工作池排空、最后关闭 `qqbot_idmap.db` 与主库 `plumebot.db`。
4. **单包可插拔 / 零残留移除**：所有 QQ 官方协议与 `idmap` 逻辑隔离在 `internal/infra/qqbot/` 与独立的 `data/qqbot_idmap.db` 内，随时可通过删包 + 删 1 行注册干净卸载。
5. **白名单接口 fail-closed**：官方高阶权限接口（群成员列表、群管理）不可用时统一明确报错与降级，绝不放宽跨会话隐私边界。

---

## 10. 测试与验证要点

所有新增测试均采用纯本地模拟（`httptest` / 本地 WebSocket 服务端 / `t.TempDir()` SQLite），**不依赖真实外网或腾讯账号**：

- **`internal/infra/sqlite` 单测**：`007_agent_platform.sql` 迁移幂等与表级非空 `CHECK`、`GetAgentPlatform`（含 `ErrNotFound`）/ `UpsertAgentPlatform`（覆盖更新、空白裁剪、空 `Agent`/`Platform` 拒绝）/ `ListAgentPlatforms` 排序 / `DeleteAllPluginSchedules` 清空计数与幂等。
- **`pkg/config` 单测**：`PLUMEBOT_QQBOT_APPID` / `PLUMEBOT_QQBOT_SECRET` 环境变量覆盖、两阶段 `Validate`（`onebot` 允许 `qqbot` 留空、`bot.platform=qqbot` 强校验密钥）、`data/.update_pending` AST 无损补全 `bot.platform` 与 `qqbot.*` 键且保留原注释与密钥隔离。
- **`infra/onebot` & `cmd/bot` 单测**：两阶段装配（`SelfID()` 先行注入 `EventService` 后再 `BindHandlers`）、连接器注册表路由、首启/升级自动 seed `agent_platform`（空默认 `onebot` 保留既有定时计划，首启直接切非 `onebot` 自动清理遗留计划，DB 已有记录优先于 YAML）、优雅退出排空顺序、`--bind-platform` 切换平台自动清理 `plugin_schedules`（同平台重复绑定不清理）与非法枚举拒绝、`--lookup-qqbot-id` 只读查询。
- **`internal/infra/qqbot` 单测**：
  - `idmap`：`80000000001` 起点生成、重启恢复不重置序列、并发 `ResolveOrCreate` 幂等去重、同库多 `kind` 隔离、`LookupOpenID` 反向查找；
  - `token`：`expires_in` 字符串与数字兼容、并发请求单飞去重、提前 60s 续期、`401` 失效自动重刷；
  - `ws`：本地 WS Server 模拟 `op=10 Hello` → `op=2 Identify (1<<25)` → `op=0 Dispatch`（含 `READY` 提取 `session_id` + `d.user.id` 及异步派发）→ `op=1` 心跳/`op=11` ACK → `op=7` 重连 `op=6 Resume` → `op=9` 退避重 `Identify` → `ctx` 取消发送 Close 帧并在在途 Worker 排空后安全退出；
  - `convert`：`GROUP_AT_MESSAGE_CREATE` / `GROUP_MESSAGE_CREATE` / `C2C_MESSAGE_CREATE` 转换、`member_nickname` 优先回落 `username`、前导空格剥离、`<@openid>` 双标识（`app_id` 与 `READY.user.id`）识别 bot 自身与普通成员转 `[@800...]`、图片附件 URL 提取；
  - `sender`：被动回复 `msg_id` 携带与 `msg_seq` 原子递增（含限流/敏感词固定文案回复）、`@` 还原 `<@member_openid>`、两步法图片上传（`files` → `msg_type=7`）、外链风控错误自动点号转义重试、非 `qqbot` 映射 ID 主动发送安全拒绝；
  - `group_manager` / `group_member`：开关关闭拒绝、`set_card` 明确拒绝、`11253` 无权限返回错误且不泄露敏感信息、成员分页拉取与映射。
- **`internal/service/admin` & `internal/service/update` & `internal/handler/web` & `008_platform_configs` 单测**：`008_platform_configs.sql` 迁移、首启从原始 YAML 无感 Seed 且不将环境变量密钥落盘；`/api/v1/platforms/configs` 密钥掩码零明文泄露、留空保留原值、`clear_*` 清空与非法 URL 校验；`/api/v1/agent-platforms` JWT 4011 拦截、合法/非法平台枚举校验、平台变更时自动清理未执行 `plugin_schedules`（同平台更新不误清）并返回 `cleared_schedules` 与审计日志验证；`POST /api/v1/system/restart` 重启触发及在线更新中互斥 `4091` 验证。
- **全量回归门禁**：每完成一个子任务均执行 `go build ./... && go vet ./... && go test -race ./...`。

---

## 11. 决策记录（已全部定案）

| 项 | 决策主题 | 定案结论 |
|---|---|---|
| A | 多平台与 Agent 关系 | **一个 Agent 绑定一个平台**，绑定关系独立存库（`agent_platform` 表）；第九阶段先行完成后端接口与平台配置入库，多 Agent 动态管理与前端页面承接至第十阶段（[agent-llm-admin-plan.md](agent-llm-admin-plan.md)） |
| B | 外部协议选择 | **不换外部网关协议**（不迁 Satori / OneBot v12 / Gensokyo），保持单二进制直连与在线自更新优势 |
| C | ZeroBot 框架处置 | **不替换不全局改写**，圈禁在 `internal/infra/onebot` 内部；新平台完全独立实现 |
| D | QQ 官方接入方式 | **仅实现 WebSocket 长连接模式**（免公网 IP/域名/HTTPS），本期不含 Webhook |
| E | `infra/qqbot` 封装策略 | **轻量自封装 OpenAPI v2 + WS**，复用 stdlib 与既有 `RomiChan/websocket`，不引入 `botgo` |
| F | ID 映射与内部零感知 | **不分库、不在内部加 `qqbot:` 前缀**；仅在 `infra/qqbot` 私有 `data/qqbot_idmap.db` 映射为 `800` 开头 11 位纯数字（未来微信预留 `810` 号段），`service` / `tools` / `plumebot-sdk` 保持 0 改动 |
| G | 官方限制拼接时机 | `<@openid>`、`msg_id`/`msg_seq`、`Authorization: QQBot` 等官方限制**仅在 `infra/qqbot` 发送瞬间组装** |
| H | 用户昵称与历史数据边界 | 入站保留 `member_nickname` / `username` 到 `SenderName`，Prompt 照常渲染 `[800...(昵称)]:`；存量 NapCat 真实 QQ 记忆与官方 `800...` 会话物理隔离、互不串台 |
| I | 跨平台定时计划处置 | **切换绑定平台时主动清理未执行的 `plugin_schedules`**，`onebot` 不做任何数字号段猜测拦截（零误伤未来真实 QQ 号/靓号） |
| J | 连接器底层配置全网页化 | `P9-005` 新增 `platform_configs` 表（`008_platform_configs.sql`）托管 `onebot` / `qqbot` 连接参数，API 出参强制掩码脱敏、留空不覆盖、环境变量最高优先级覆盖且不落库 |
| K | 网页端一键优雅重启与阶段衔接 | 提供 `POST /api/v1/system/restart`（与在线更新互斥）支持跨平台变更一键重启；多 Agent / LLM 入库与 Angel White 前端控制台拆分为第十阶段 `P10-001`～`P10-003` |

---

## 12. roadmap 承接拆解

在 [roadmap.md](roadmap.md) 中，「第九阶段｜多平台连接器与 QQ 官方机器人接入」包含 5 个独立可验收任务（严格遵守一次只完成一个任务的执行规范）：

1. **P9-001**：`domain.Connector` 接口、`entity.AgentPlatform` 实体、`007_agent_platform.sql` 迁移（含非空 `CHECK`）、SQLite `agent_platform` CRUD 与 `DeleteAllPluginSchedules` 实现及单测；
2. **P9-002**：`pkg/config` 扩展 `bot.platform` 与 `qqbot` 段（含 env 覆盖、校验、AST 补全）、`infra/onebot/connector.go` 薄包装（`BindHandlers` 两阶段绑定）、`cmd/bot` 连接器注册表/启动绑定解析/有序排空退出与 `--bind-platform` CLI 标志（切换平台自动清理未执行 `plugin_schedules`）及单测；
3. **P9-003**：`internal/infra/qqbot` 通信底座（`800` 号段 `idmap` 持久化双向映射、`token` 自动续期、`openapi` v2 客户端、`ws` Gateway 状态机记录 `session_id`+`READY.user.id` 及在途 Worker 排空退出与本地 mock 单测）；
4. **P9-004**：`internal/infra/qqbot` 业务适配闭合（`convert` 双标识 `@bot` 自识别、`sender` 被动/主动/限流敏感词兜底/两步发图/外链重试、`group_manager`、`group_member`、`qqbot`）、`cmd/bot` 注册 `"qqbot"` 与 `--lookup-qqbot-id` 及端到端单测；
5. **P9-005（扩充收官）**：`008_platform_configs.sql` 平台连接配置入库（首启无感 Seed + env 叠加不落库 + `cmd/bot` 启动接线）、`domain.Admin` / `service/admin` / `handler/web` 的 `/api/v1/platforms/configs` 与 `/api/v1/agent-platforms` 管理接口，以及 `domain.UpdateService.RequestRestart` / `POST /api/v1/system/restart` 优雅重启端点与全套单测（第九阶段内 `web/` 前端页面保持 0 改动）。

后续紧接 **「第十阶段｜多 Agent 管理、LLM 配置入库与管理控制台」**（详见 [agent-llm-admin-plan.md](agent-llm-admin-plan.md)）：
- **P10-001**：`009_agents_and_llm.sql`（`llm_models`、`llm_settings`、`agents` 与部分唯一索引）、单条 `LEFT JOIN` 聚合查询、首启从原始 YAML 无损 Seed、`--bind-platform` 适配活跃 Agent 与 `config.Validate` 兼容；
- **P10-002**：`/api/v1/llm/*` 与 `/api/v1/agents/*` 管理接口及 `domain.AgentRuntimeReloader` 同平台免重启热重载引擎；
- **P10-003**：Angel White Vue 3 前端控制台升级（「智能体与人格」一体化页 + 「模型与平台」页 + 需重启提示横幅与一键优雅重启重连闭环）。
