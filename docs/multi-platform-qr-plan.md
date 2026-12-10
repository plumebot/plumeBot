# PlumeBot 多平台连接配置池与二维码扫描连接计划书

> 状态：**已落地（P12-001～P12-005 全部完成）**
> 日期：2026-12-10
> 关联文档：[architecture.md](architecture.md)、[roadmap.md](roadmap.md)、[qqbot-plan.md](qqbot-plan.md)、[agent-llm-admin-plan.md](agent-llm-admin-plan.md)、[CLAUDE.md](../CLAUDE.md)
> 本文档只做**架构、协议流程、数据模型、API 契约、安全护栏与任务拆分**，不含业务代码实现。

---

## 1. 背景、事实核实与设计目标

### 1.1 背景与痛点

当前 PlumeBot 在第十阶段落地了多 Agent 管理（`agents` 表与全局唯一活跃索引 `idx_agents_single_active`），但平台连接层仍保留第九阶段的「每平台单份配置」约束：

1. `platform_configs` 表以 `platform`（`onebot` / `qqbot`）作为主键，无法同时保存多套账号或凭证（例如同时维护正式环境 QQBot 主号、沙箱调试 QQBot，或主号/小号多个 NapCat 实例）。
2. `agent_platform` 表仅按 `platform` 类型绑定 Agent，不同 Agent 无法分别绑定同一平台下的不同账号配置。
3. 连接建立仍需用户手动打开第三方后台或翻看 Docker 日志/另开 NapCat WebUI 才能扫码与拷贝凭证，缺少管理台内一体化的扫码连接闭环。

### 1.2 协议事实核实

在制定本方案前，已针对两大主流平台的扫码能力核实如下事实：

1. **QQ 官方机器人（QQBot）支持官方扫码绑定**：
   - 腾讯开放平台提供官方设备流扫码绑定协议（对应官方 Node.js SDK `@tencent-connect/qqbot-connector`）。
   - 核心接口位于 `q.qq.com`：
     - **创建绑定任务**：`POST https://q.qq.com/lite/create_bind_task`，客户端本地随机生成 32 字节 AES-256-GCM 密钥并提交，服务端返回 `task_id`；前端或服务端据此拼接官方授权链接（如 `https://q.qq.com/qqbot/openclaw/connect.html?task_id=...`）生成二维码供手机 QQ 扫码确认。
     - **轮询绑定结果**：`POST https://q.qq.com/lite/poll_bind_result`，按固定周期轮询（如每 2 秒一次），状态码区分等待扫码/确认（`0`/`1`）、绑定成功（`2`）与过期（`3`）。
     - **本地解密凭证**：绑定成功响应携带 `bot_appid`（`AppID`）与 Base64 编码的 `bot_encrypt_secret`（格式为 `12 字节 IV || 密文 || 16 字节 GCM Tag`），使用首步本地保留的 32 字节密钥以 `AES-256-GCM` 在服务端内存直接解密出 `AppSecret`，全程明文密钥不经不安全通道回传前端。
   - **技术可行性**：上述流程完全可由 **纯 Go 标准库**（`crypto/aes`、`crypto/cipher`、`crypto/rand`、`net/http`）实现，**零 Node.js 依赖**，保持 PlumeBot 单二进制即开即用特性。
   - **实施前置核验**：在实施 `P12-003` 编码前，必须对照最新 `@tencent-connect/qqbot-connector` 源码或实测抓包核验 `create_bind_task` 与 `poll_bind_result` 的精确请求/响应 JSON 字段名与错误码。

2. **NapCat（OneBot v11）支持 WebUI 扫码登录**：
   - NapCat 内置 WebUI HTTP API（默认端口 `6099`）：
     - **鉴权**：`POST /api/auth/login`，提交 `{"hash": sha256("<webui_token>.napcat")}` 换取 Bearer Token。
     - **获取二维码**：`POST /api/QQLogin/GetQQLoginQrcode`，返回二维码图像 Base64（`data:image/png;base64,...`）与链接。
     - **轮询登录态**：`POST /api/QQLogin/CheckLoginStatus`，返回 `isLogin`、`uin`（QQ 号）、`nick` 等字段；登录成功后，PlumeBot 后端可自动将 `uin` 回填到对应 OneBot 配置的 `self_id`。

### 1.3 核心设计目标

1. **具名多平台配置池**：对齐 `llm_models` 的成熟范式，将 `platform_configs` 升级为以 `name` 为主键的具名配置池，支持保存多套 `qqbot` / `onebot` 配置（含备注名称 `display_name`），并平滑预留未来 `wechat` 等平台扩展。
2. **Agent 1:1 绑定具体配置**：维持「多配置存储、单活跃 Agent 运行」（`idx_agents_single_active`）运行模型，每个 Agent 绑定一份具体的 `platform_config`；同配置切换 Agent **免重启热重载**，跨配置（含同平台不同账号）触发 `restart_required: true` 并清理残留定时计划后一键优雅重启。
3. **统一扫码连接抽象**：在 `domain` 层定义与平台无关的 `QRConnectProvider` 抽象及有界会话生命周期，管理端提供统一的 `start / poll / cancel` API 与前端通用扫码弹窗，落地 **QQBot 官方扫码绑定凭证**，OneBot 保持通过 NapCat 原生方式登录并在配置池管理 WebSocket 凭证。
4. **严格分层与零回归**：严守 `CLAUDE.md` DDD 分层规则、`queries.go` SQL 收口、零 N+1 查询、消息热路径 0 额外查库，以及密钥永不明文回显/入日志。

---

## 2. 范围边界

### 2.1 本期包含

- **存储与无损迁移（`P12-001`）**：`013_multi_platform_configs.sql` 单事务重建 `platform_configs` 为具名配置池并迁移存量 `onebot`/`qqbot` 数据；扩展 `agent_platform` 增加 `platform_config` 与 `active_platform_config` 列；单条 `LEFT JOIN` 聚合查询；引用保护禁删；按配置名隔离的环境变量覆盖规则；启动装配与 CLI `--bind-platform` 兼容。
- **配置池管理 API 与热重载判定升级（`P12-002`）**：`/api/v1/platforms/configs` 完整 CRUD；Agent API 扩展 `platform_config` 绑定与 `runtime_platform_config` 状态追踪；重启判定与定时计划清理升级为按具体配置名比对。
- **统一扫码连接抽象与 QQBot 扫码适配（`P12-003`）**：`domain.QRConnectProvider`、内存有界扫码会话池（并发上限 + TTL 清理 + 密钥清零 + 单会话轮询互斥）、QQBot 扫码绑定适配器（纯 Go AES-256-GCM 解密 + 本地二维码渲染）及扫码管理 API。
- **Angel White 前端改造（`P12-004`）**：`NexusTab.vue` 升级为「IM 平台连接配置池」+ 通用扫码弹窗 `QRConnectModal.vue`；`PersonaTab.vue` 升级为绑定具体连接配置；`useRestart.js` 适配配置级重启提示。
- **全量联调与验证（`P12-005`）**：覆盖存储迁移、引用保护、环境变量防串扰、扫码加解密与状态机、`httptest` mock 测试、全量 `go test -race ./...` 与前端 `vite build`。

### 2.2 明确排除

- **同进程多 Agent 并发拉起多个连接器同时在线**：本期仍保持「多配置存储、单 `is_active = 1` 实例运行」，`ZeroBot` 单例与多上下文并发隔离不在本期范围。
- **QQ 官方 Webhook（HTTPS 回调 + Ed25519 验签）**：仅保留现有免公网 IP 的 WebSocket Gateway 长连接模式。
- **第三方外部二维码生成服务**：严禁将含 `task_id` 的 QQBot 授权链接发给外部在线二维码 API 生成图片，二维码图像必须由后端纯 Go 本地生成 PNG DataURL 或前端纯本地渲染（NapCat 直接使用其返回 Base64）。
- **微信连接器具体实现**：本期仅通过 `QRConnectProvider` 与 JSON 配置模型预留扩展口，不实现 `internal/infra/wechat/`。
- **NapCat（OneBot）私有 WebUI 扫码代理**：NapCat WebUI HTTP API（`/api/auth/login`、`/api/QQLogin/*`）属于非 OneBot 标准的未文档化私有接口，跨版本字段差异较大且需额外暴露 6099 管理端口；为保证稳定性，不予纳入台内扫码代理，OneBot 保持通过 NapCat 原生方式登录并在配置池管理 WebSocket 连接凭证。

---

## 3. 总体架构与 DDD 分层设计

### 3.1 总体架构总图

```mermaid
flowchart TB
    WebUI["web/ (Angel White Vue 3: NexusTab 配置池 + QRConnectModal + PersonaTab)"] -->|"HTTP /api/v1/*"| WebH["internal/handler/web (PlatformHandler / AgentHandler)"]
    WebH -->|"domain.Admin"| AdminSvc["internal/service/admin (配置池校验 / 引用保护 / 有界扫码会话池)"]
    AdminSvc -->|"domain.Storage"| DB[("data/plumebot.db (platform_configs / agent_platform / agents / persona)")]
    AdminSvc -->|"domain.QRConnectProvider"| QRReg["扫码适配器注册表"]
    QRReg -->|"platform = qqbot"| QQR["infra/qqbot/qr.go (q.qq.com + AES-256-GCM 解密)"]
    QRReg -->|"platform = onebot"| OQR["infra/onebot/qr.go (NapCat WebUI /api/QQLogin/*)"]
    DB <--> Main["cmd/bot (启动装配 / runtimePlatformConfig / Reloader)"]
    ENV["环境变量 (按配置名隔离 + 全局兼容兜底)"] -->|"内存最高优先级覆盖"| Main
    Main -->|"实例化活跃连接器"| Conn["domain.Connector (onebot / qqbot)"]
```

### 3.2 扫码连接端到端时序图

#### 3.2.1 QQBot 扫码绑定凭证（支持「更新已有配置」与「扫码新建配置」）

```mermaid
sequenceDiagram
    participant U as "管理员 (手机 QQ + 浏览器)"
    participant FE as "前端 QRConnectModal"
    participant Adm as "service/admin (扫码会话池)"
    participant QQ as "infra/qqbot/qr.go"
    participant TX as "腾讯 q.qq.com"
    participant DB as "SQLite platform_configs"

    U->>FE: "点击 扫码绑定 / 扫码新建"
    FE->>Adm: "POST /api/v1/platforms/configs/:name/qr/start (或 /qr/start)"
    Adm->>QQ: "Start(ctx, target)"
    QQ->>QQ: "crypto/rand 生成 32B AES-256-GCM 密钥"
    QQ->>TX: "POST /lite/create_bind_task (提交公钥/加密参数)"
    TX-->>QQ: "返回 task_id 与授权链接"
    QQ->>QQ: "本地生成 PNG DataURL (不经过外网)"
    QQ-->>Adm: "返回 QRStartResult{Handle, QRImageDataURL, ExpiresAt}"
    Adm-->>FE: "返回 {session_id, qr_image, expires_at}"
    FE->>U: "弹窗展示二维码"

    loop "每 2 秒轮询一次"
        FE->>Adm: "GET /api/v1/platforms/qr/sessions/:session_id"
        Adm->>QQ: "Poll(ctx, handle)"
        QQ->>TX: "POST /lite/poll_bind_result (task_id)"
        alt "等待 / 已扫码"
            TX-->>QQ: "status = 0 或 1"
            QQ-->>Adm: "Status = pending | scanned"
            Adm-->>FE: "返回当前状态与倒计时"
        else "用户确认成功"
            TX-->>QQ: "status = 2, bot_appid, bot_encrypt_secret"
            QQ->>QQ: "AES-256-GCM 本地解密得 AppSecret 并清零临时密钥"
            QQ-->>Adm: "Status = succeeded, 凭证载荷"
            Adm->>DB: "原子写入/更新 platform_configs (仅存库不返前端)"
            Adm-->>FE: "返回 status=succeeded, 脱敏 config, restart_required"
        end
    end
```

#### 3.2.2 NapCat（OneBot）扫码登录并自动回填 QQ 号

```mermaid
sequenceDiagram
    participant U as "管理员 (手机 QQ + 浏览器)"
    participant FE as "前端 QRConnectModal"
    participant Adm as "service/admin"
    participant OB as "infra/onebot/qr.go"
    participant NC as "NapCat WebUI (:6099)"
    participant DB as "SQLite platform_configs"

    U->>FE: "在 OneBot 配置点击 扫码登录"
    FE->>Adm: "POST /api/v1/platforms/configs/:name/qr/start"
    Adm->>OB: "Start(ctx, target) (注入 webui_url / webui_token)"
    OB->>NC: "POST /api/auth/login (sha256(token + .napcat))"
    NC-->>OB: "返回 Bearer Credential"
    OB->>NC: "POST /api/QQLogin/GetQQLoginQrcode"
    NC-->>OB: "返回二维码 Base64 与跳转 URL"
    OB-->>Adm: "返回 QRStartResult"
    Adm-->>FE: "弹窗展示 NapCat 二维码"

    loop "每 2 秒轮询一次"
        FE->>Adm: "GET /api/v1/platforms/qr/sessions/:session_id"
        Adm->>OB: "Poll(ctx, handle)"
        OB->>NC: "POST /api/QQLogin/CheckLoginStatus"
        alt "isLogin = true"
            NC-->>OB: "返回 uin (QQ 号) 与 nick"
            OB-->>Adm: "Status = succeeded, SelfID = uin"
            Adm->>DB: "自动更新该配置的 self_id"
            Adm-->>FE: "返回 status=succeeded, 脱敏 config (含新 self_id), restart_required"
        end
    end
```

### 3.3 模块改动与零改动受保护清单

| 模块 / 包 | 改动性质 | 说明 |
|---|---|---|
| `internal/domain/` | **增量扩展** | 新增 `QRConnectProvider`、扩展 `entity.PlatformConfig` / `entity.AgentProfile` / `entity.QRConnect*`、扩展 `Storage` 与 `Admin` 接口（零第三方依赖、entity 无 json tag） |
| `internal/infra/sqlite/` | **增量扩展** | 新增 `013_multi_platform_configs.sql`；`platform_config.go` / `agent_platform.go` / `agent_llm.go` / `queries.go` 适配具名配置池与单条 `LEFT JOIN` |
| `internal/infra/qqbot/` | **增量扩展** | 新增 `qr.go` 实现 `domain.QRConnectProvider`（纯 Go `q.qq.com` 对接 + AES-256-GCM 解密 + 本地 PNG 二维码生成） |
| `internal/infra/onebot/` | **增量扩展** | 新增 `qr.go` 实现 `domain.QRConnectProvider`（对接 NapCat WebUI 登录与状态检查）；既有 `onebot.go` / `convert.go` / `sender.go` 等 **0 修改** |
| `internal/service/admin/` | **增量扩展** | 配置池 CRUD、删除引用保护、按配置名环境变量掩码、有界扫码会话管理器、`runtimePlatformConfig` 重启判定 |
| `internal/handler/web/` | **增量扩展** | `handler_platform.go` / `handler_agent.go` 与 `dto/request` / `dto/response` 扩展路由与字段映射 |
| `cmd/bot/` | **增量改造** | `connector.go` / `main.go` / `cli.go` 按 `runtimePlatformConfig` 加载具体配置并传递至管理面与 `Reloader` |
| `web/` | **前端升级** | `NexusTab.vue`（配置池 + `QRConnectModal.vue`）、`PersonaTab.vue`（绑定具名配置）、`useRestart.js` |
| **零改动受保护模块** | **0 修改** | `internal/service/event/`、`internal/service/memory/`、`internal/service/control/`、`internal/service/agent/`、`internal/service/plugin/`、`internal/infra/ai/`、`github.com/plumebot/plumebot-sdk` |

### 3.4 `domain` 层核心契约设计

- **实体扩展（`internal/domain/entity/platform.go` & `agent_llm.go`）**：
  - `PlatformConfig` 新增 `Name`（唯一标识，如 `qqbot-prod`）、`DisplayName`（可读备注）、`CreatedAt`、`UpdatedAt`。
  - `OneBotPlatformConfig` 新增可选 `WebUIURL`、`WebUIToken`（仅用于后端代理 NapCat 扫码登录）。
  - `PlatformConfigView` / `OneBotConfigView` 增加 `Name`、`DisplayName`、`WebUIURL`、`WebUITokenSet`、`WebUITokenMasked`、`IsRunning`（是否当前运行时连接器正在使用）。
  - `AgentProfile` / `AgentProfileView` 新增 `PlatformConfig`、`PlatformConfigDisplayName`、`ActivePlatformConfig`；`AgentList` 新增 `RuntimePlatformConfig`。
  - 新增扫码纯实体：`QRConnectStatus`（`pending` / `scanned` / `succeeded` / `expired` / `error` / `already_logged_in`）、`QRConnectTarget`、`QRStartResult`、`QRPollResult`、`QRSessionView`、`QRSessionPollView`。

- **扫码提供方接口（`internal/domain/qr.go`）**：
  - `QRConnectProvider`：
    - `Platform() string`：返回所属平台标识（`onebot` / `qqbot`）。
    - `Start(ctx context.Context, target entity.QRConnectTarget) (entity.QRStartResult, error)`：发起扫码会话，返回前端可展示的二维码图像 DataURL 与不透明服务端句柄（如包含 `task_id` 与内存临时密钥）。
    - `Poll(ctx context.Context, handle any) (entity.QRPollResult, error)`：查询当前扫码状态；成功时返回提取出的凭证增量（QQBot 返回 `AppID` + 明文 `ClientSecret`；OneBot 返回 `SelfID`），由 `service/admin` 在服务端直接落库并立即丢弃明文。

---

## 4. 数据库 Schema、无损迁移与零 N+1 查询

### 4.1 `013_multi_platform_configs.sql` 无损迁移设计

在单个迁移事务内完成表结构升级与存量数据平滑迁入（不改动 `001`～`012` 已有迁移文件）：

1. **重建 `platform_configs` 为具名配置池**：
   - 新建 `platform_configs_v2`：
     - `name TEXT PRIMARY KEY CHECK (length(trim(name)) > 0)`
     - `display_name TEXT NOT NULL DEFAULT ''`
     - `platform TEXT NOT NULL CHECK (length(trim(platform)) > 0)`
     - `config_json TEXT NOT NULL DEFAULT '{}'`
     - `created_at INTEGER NOT NULL DEFAULT 0`
     - `updated_at INTEGER NOT NULL DEFAULT 0`
   - 从旧 `platform_configs` 全量迁移数据：
     - `name = platform`（即原 `onebot` 保持为 `name = 'onebot'`，原 `qqbot` 保持为 `name = 'qqbot'`）；
     - `display_name` 分别初始化为 `'默认 OneBot (NapCat)'` 与 `'默认 QQ 官方机器人'`；
     - `created_at = updated_at`。
   - 删除旧表并将 `platform_configs_v2` 重命名为 `platform_configs`，建立索引 `CREATE INDEX IF NOT EXISTS idx_platform_configs_platform ON platform_configs(platform)`。

2. **扩展 `agent_platform` 表**：
   - `ALTER TABLE agent_platform ADD COLUMN platform_config TEXT NOT NULL DEFAULT ''`
   - `ALTER TABLE agent_platform ADD COLUMN active_platform_config TEXT NOT NULL DEFAULT ''`
   - 回填存量绑定：`UPDATE agent_platform SET platform_config = platform WHERE platform_config = ''`；`UPDATE agent_platform SET active_platform_config = active_platform WHERE active_platform_config = '' AND active_platform <> ''`。

### 4.2 零 N+1 查询与引用保护

1. **单条 `LEFT JOIN` 聚合查询**：
   - `sqlSelectAgentProfileBase` 升级为 `agents a LEFT JOIN persona p ON p.agent = a.name LEFT JOIN agent_platform ap ON ap.agent = a.name LEFT JOIN platform_configs pc ON pc.name = COALESCE(NULLIF(trim(ap.platform_config), ''), ap.platform)`，**1 次查询**同时取齐 `platform`、`platform_config`、`platform_config_display_name`、`active_platform`、`active_platform_config`，0 次循环查库，消息收发热路径依然保持 **0 次查询**。
2. **单事务删除引用保护**：
   - `DeletePlatformConfig(ctx, name)` 在单事务内检查：
     - 若目标等于当前运行中配置 `runtimePlatformConfig`，拒绝删除；
     - 查询 `agent_platform` 中 `platform_config = name` 的所有 Agent 名称，若非空返回 `entity.ConflictErrorf("平台配置 %q 正被 Agent (%s) 引用，禁止删除", ...)`（HTTP `409`）。

---

## 5. 环境变量隔离、热重载/重启判定与多配置边界

### 5.1 环境变量按配置名隔离覆盖（防串扰）

若保留旧的全局环境变量无条件覆盖所有 `qqbot` 配置，会导致新建的多套 QQBot 配置在运行期被强制覆盖成同一个 `AppID`。因此制定以下优先级规则（高 → 低，且环境变量值**永不写回数据库**）：

1. **按配置名隔离变量**（名称转大写，非 `[A-Z0-9_]` 字符替换为 `_`，与 `PLUMEBOT_APIKEY_<NAME>` 规则完全一致）：
   - OneBot：`PLUMEBOT_SELFID_<NAME>`、`PLUMEBOT_ONEBOT_TOKEN_<NAME>`、`PLUMEBOT_ONEBOT_WEBUI_TOKEN_<NAME>`
   - QQBot：`PLUMEBOT_QQBOT_APPID_<NAME>`、`PLUMEBOT_QQBOT_SECRET_<NAME>`
2. **存量全局变量兼容兜底**：
   - `PLUMEBOT_SELFID` 仅在配置名 `name == "onebot"` 且未设置 `PLUMEBOT_SELFID_ONEBOT` 时生效；
   - `PLUMEBOT_QQBOT_APPID` / `PLUMEBOT_QQBOT_SECRET` 仅在配置名 `name == "qqbot"` 且对应按名变量未设置时生效。

### 5.2 热重载与重启判定矩阵

启动时记录 `runtimePlatform`（实际运行平台类型）与 `runtimePlatformConfig`（实际运行具名配置名），管理面依据**具体配置名**而非仅平台类型判定：

| 操作场景 | 是否同一配置名 | 热重载 / 重启行为 | 定时计划清理 (`plugin_schedules`) |
|---|---|---|---|
| 切换活跃 Agent（或编辑活跃 Agent 参数/模型/工具） | `target.PlatformConfig == runtimePlatformConfig` | **免重启热重载**（`ReloadActiveAgent`） | 不清理 |
| 切换活跃 Agent（即使同属 `qqbot` 或同属 `onebot`） | `target.PlatformConfig != runtimePlatformConfig` | 返回 `restart_required: true`，提示需优雅重启 | **清理全部未执行计划** |
| 编辑活跃 Agent 更换其 `platform_config` | `next.PlatformConfig != runtimePlatformConfig` | 返回 `restart_required: true`，提示需优雅重启 | **清理全部未执行计划** |
| 编辑配置池中**正在运行**的那份配置（含扫码更新它） | `name == runtimePlatformConfig` | 返回 `restart_required: true` | 不清理 |
| 编辑或删除配置池中**未在运行**的其他配置 | `name != runtimePlatformConfig` | 返回 `restart_required: false` | 不清理 |

### 5.3 多 QQBot 配置与 `qqbot_idmap.db` 边界

- 腾讯官方 OpenAPI v2 下发的 `group_openid` / `member_openid` 按机器人 `AppID` 维度独立加密生成，不同机器人的 `openid` 天然全局唯一。
- `data/qqbot_idmap.db` 已有 `UNIQUE(kind, openid)` 约束，不同 `AppID` 的群/成员与 `("bot", app_id)` 自动分配互不冲突的 `800...` 短号与独立 `SelfID`，会话上下文与记忆天然隔离、互不串话。
- 跨配置切换时强制清空 `plugin_schedules`，防止原 `AppID` 的定时主动消息在切换后误发或因目标 `openid` 跨应用不可达而报错。

### 5.4 CLI `--bind-platform` 兼容

- `cmd/bot/cli.go` 的 `--bind-platform <target>` 支持直接传入具名配置名（如 `--bind-platform qqbot-prod`）。
- 传入 `"onebot"` 或 `"qqbot"` 时自动匹配同名默认配置；若目标配置不存在则给出明确中文错误并列出当前已配置的连接池名称。

---

## 6. REST API 契约

### 6.1 平台配置池接口

| 方法与路径 | 用途 | 关键请求/响应说明 |
|---|---|---|
| `GET /api/v1/platforms/configs` | 列出全部连接配置 | 返回 `{items: PlatformConfigView[], runtime_config, runtime_platform, supported_platforms}`，含 `is_running`、`ready`、`missing_fields`、`env_overridden` |
| `POST /api/v1/platforms/configs` | 新增具名连接配置 | 入参 `{name, display_name, platform, ...}`；校验 `name` 合法性与平台类型，返回脱敏视图 |
| `GET /api/v1/platforms/configs/:name` | 查询单个配置视图 | 不存在返回 `404` |
| `PUT /api/v1/platforms/configs/:name` | 更新指定连接配置 | `platform` 不可变；密钥字段留空保留原值、`clear_* = true` 清空；返回 `{config, restart_required}` |
| `DELETE /api/v1/platforms/configs/:name` | 删除指定连接配置 | 若被 Agent 引用或正在运行，返回 `409 Conflict` |

### 6.2 二维码扫码连接接口

| 方法与路径 | 用途 | 关键请求/响应说明 |
|---|---|---|
| `POST /api/v1/platforms/configs/:name/qr/start` | 对已有配置发起扫码 | QQBot 扫码重绑凭证；OneBot 通过配置内 `webui_url` / `webui_token`（请求体可选临时覆盖）发起 NapCat 扫码登录；返回 `{session_id, platform, config_name, qr_image, expires_at, status}` |
| `POST /api/v1/platforms/qr/start` | 扫码并新建配置 | 仅支持支持扫码获取完整凭证的平台（如 `qqbot`）；入参 `{name, display_name, platform, sandbox}`，成功后自动创建配置 |
| `GET /api/v1/platforms/qr/sessions/:session_id` | 轮询扫码状态 | 返回 `{session_id, status, message, expires_at, account_hint, config?, restart_required}`；**成功时服务端已原子落库，仅返回脱敏视图，绝不返回明文密钥** |
| `DELETE /api/v1/platforms/qr/sessions/:session_id` | 取消扫码会话 | 立即销毁会话并清零内存临时密钥 |

### 6.3 Agent 接口增量字段

- `request.UpsertAgent`：新增 `platform_config string`（若仅传旧字段 `platform` 则兼容回落同名默认配置，保障存量脚本兼容）。
- `response.AgentProfileView`：新增 `platform_config`、`platform_config_display_name`、`active_platform_config`。
- `response.AgentList`：新增 `runtime_platform_config`。

---

## 7. 安全与稳定性护栏

1. **有界扫码会话池**：`service/admin` 内存维护扫码会话管理器，限制最大并发活跃会话数（如 `16`），单会话默认 TTL 5 分钟，每次 `Start` / `Poll` 惰性清理过期会话并支持停机释放，严防无界内存增长。
2. **临时密钥内存清零与零泄露**：QQBot 32 字节 AES-256-GCM 密钥仅驻留服务端内存会话结构体；一旦解密完成落库、过期或被取消，立即 `clear(keyBytes)` 归零并删除会话；`AppSecret`、`WebUIToken`、`AccessToken` 与解密原文严禁进入任何日志、报错文本或 HTTP 响应。
3. **二维码本地生成（零外链泄露）**：QQBot 官方接口下发的授权链接包含敏感 `task_id`，严禁拼给外部在线二维码生成网站；后端使用纯 Go 本地库或纯标准库实现生成 PNG DataURL（或直接返回经前端纯本地 Canvas/SVG 绘制），NapCat 直接透传其返回的安全 Base64。
4. **出站 HTTP 护栏**：对接 `q.qq.com` 与 NapCat `webui_url` 时强制校验证书与 URL Scheme（仅允许 `http://` / `https://`）、统一设置 10s 请求超时与 `io.LimitReader`（上限 2MB）防恶意大响应。
5. **防刷限流**：`qr/start` 路由复用每 IP 限流策略，防止高频创建外部绑定任务。

---

## 8. 前端改造设计（Angel White / Seraph Orrery）

严格沿用 [main.css](file:///D:/vscode/VsCodeWork/plumebot/web/src/styles/main.css) 的视觉体系与零外部 UI 库原则：

1. **`NexusTab.vue`（「模型与平台 · IM 平台连接配置池」）**：
   - 将原固定两张静态卡片升级为与上方「LLM 模型端点池」对称的动态配置池：工具栏（`+ 新增平台配置`、平台筛选芯片 `全部 / QQ 官方机器人 / OneBot (NapCat)`、刷新）+ 配置列表（展示标识名、备注、平台类型、核心账号/地址、就绪态、运行中徽章、`ENV 托管` 徽章）+ 内联新增/编辑抽屉。
   - **扫码入口**：
     - QQBot 配置支持「扫码绑定」按钮，新增时支持切换「扫码一键授权」或「手动填写 AppID/Secret」；
     - OneBot 配置新增可选的 `WebUI 地址 (webui_url)` 与 `WebUI Token (webui_token)` 字段，操作栏提供「扫码登录」按钮。
   - **通用扫码弹窗 `QRConnectModal.vue`**：居中 Angel White 鎏金卡片浮层，展示平台徽章、目标配置名、二维码图片、有效期倒计时、实时状态指示（等待扫码 → 已扫码请在手机确认 → 绑定/登录成功 / 已过期刷新重试），轮询成功后自动刷新列表并按 `restart_required` 联动顶部重启横幅。

2. **`PersonaTab.vue`（「智能体与人格」）**：
   - 智能体卡片徽章同步展示「具体配置名 + 平台类型」（如 `qqbot-prod · QQ 官方机器人`），`restart_pending` 提示精确到目标配置名。
   - 「④ 连接平台绑定」升级为「④ 连接配置绑定」：按平台分组渲染来自配置池的全部具名配置单选卡片，显示每份配置的就绪状态、缺失字段、「当前运行中」标记与快捷跳转「模型与平台」入口。

3. **`useRestart.js`**：
   - 将 `syncAgentsRestartState` 的比对基准升级为 `runtime_platform_config`，并在横幅提示中展示具体目标配置名与当前运行配置名。

---

## 9. 第十二阶段任务拆分与验收清单（`P12-001`～`P12-005`）

| 任务编号 | 任务名 | 核心内容 | 涉及模块 | 启动条件 | 验收标准 |
|---|---|---|---|---|---|
| `P12-001` | 多配置池存储与无损迁移 | `013_multi_platform_configs.sql`、具名配置池 CRUD、引用保护、`agent_platform` 扩展、单条 `LEFT JOIN`、按名环境变量覆盖、CLI 兼容 | `domain`、`infra/sqlite`、`cmd/bot` | 方案确认立项 | 旧库升级无损迁移；引用中配置禁删；单测覆盖迁移、并发、环境变量不串扰 |
| `P12-002` | 配置池管理 API 与热重载判定 | `/api/v1/platforms/configs` CRUD、Agent `platform_config` 绑定与 `runtime_platform_config` 重启/清理判定 | `domain`、`service/admin`、`handler/web` | `P12-001` 完成 | 同配置切 Agent 热重载；同平台不同配置触发重启与清理；handler/service 单测全绿 |
| `P12-003` | 统一扫码连接抽象与双平台适配 | `QRConnectProvider`、有界会话池（TTL/清零）、QQBot `q.qq.com` 扫码 + AES-256-GCM 解密、NapCat WebUI 扫码代理与 `self_id` 回填、扫码 API | `domain`、`infra/qqbot`、`infra/onebot`、`service/admin`、`handler/web` | `P12-002` 完成 | 提前核验 QQBot 最新字段；`httptest` 完整覆盖扫码成功/过期/取消/并发上限/密钥不回显 |
| `P12-004` | Angel White 前端控制台升级 | `NexusTab.vue` 配置池、`QRConnectModal.vue` 通用扫码弹窗、`PersonaTab.vue` 具体配置绑定、`useRestart.js` 升级 | `web/` | `P12-002`、`P12-003` 完成 | `npm run build` 无报错；桌面与移动端（768px）响应式正常，无外部 UI 库依赖 |
| `P12-005` | 全链路联调与回归验收 | 端到端冒烟（含多配置切换重启、扫码落库、旧库升级兼容性）、全仓静态检查与竞态测试 | 全部 | `P12-004` 完成 | `go build ./...`、`go vet ./...`、`go test -race ./...`、`npm run build` 全部通过 |
