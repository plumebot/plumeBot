# PlumeBot 开发阶段规划

> 单人项目，按架构分层逐步构建。每个阶段完成后进入下一阶段，不跨阶段开发。

---

## 总览

| 阶段 | 内容 | 产出 |
|------|------|------|
| 第一阶段 | 项目骨架 | 可编译、零外部依赖的空框架 | ✅ |
| 第二阶段 | 基础设施接入 | ZeroBot 连通 NapCat + eino 可用 + SQLite 落盘 | ✅ |
| 第三阶段 | 记忆系统 | 上下文窗口 + 画像 + 压缩摘要 | ✅ |
| 第四阶段 | 人格与插件 | 人格模板化 + 子进程插件加载 | ✅ |
| 第五阶段 | 触发控制 | mention/auto 模式 + 状态规则 | ✅ |
| 第六阶段 | 联调验收 | 完整消息链路跑通，bot 可对话 | ✅（P6-001～P6-005 全部完成） |
| 第七阶段 | 管理后端 | 配置管理 Web 后端 + 简易前端页 | ✅（P7-001、P7-002、P7-003 已完成） |
| 第八阶段 | 自动更新与发布 | GitHub Actions 多平台发布 + 在线自更新重启 + 配置按需补全 | ✅（P8-001～P8-004 已完成） |
| 第九阶段 | 多平台连接器与 QQ 官方机器人 | 连接器可插拔抽象 + Agent 平台绑定与配置入库 + QQ 官方机器人 WebSocket 轻量接入 + 管理 API 与优雅重启 | ✅（P9-001～P9-005 已完成） |
| 第十阶段 | 多 Agent 管理、LLM 配置入库与管理控制台 | LLM 模型池与多 Agent 入库 + 同平台热重载 + Angel White 一体化前端控制台 | ✅（P10-001～P10-003 已完成） |
| 第十一阶段 | 后台索引、存储瘦身与通信链路性能优化 | 召回 SQL 计划重构与覆盖索引 + 旧代派生索引清理与 VACUUM 瘦身 + 后台轮询事件化休眠 + QQBot 预刷续期与网关缓存 | ✅（P11-001～P11-003 已完成） |
| 第十二阶段 | 多平台连接配置池与二维码扫描连接 | 具名平台配置池（`013` 无损迁移）+ Agent 1:1 绑定具体配置 + 纯 Go 本地 QR 生成 + QQBot/NapCat 双平台扫码连接 + 前端配置池与通用扫码弹窗 | ✅（P12-001～P12-005 已完成） |

---

## 第一阶段｜项目骨架

目标：Go DDD 分层工程骨架，可编译，不接入任何外部服务。

| 任务编号 | 任务名 | 内容 | 优先级 | 涉及模块 | 启动条件 | 验收标准 | 状态 |
|---|---------|------|:---:|------|------|------|:--:|
| P1-001 | Go module 初始化 | `go mod init plumebot`，创建目录骨架（cmd/、internal/domain/、internal/service/、internal/handler/、internal/infra/、pkg/），写入 .gitignore (Go 标准) | P0 | 根工程 | 无 | `go mod tidy` 无报错；目录结构匹配 CLAUDE.md | ✅ |
| P1-002 | 配置加载 (pkg/config) | 定义 Config 结构体（Bot、Log、Control），使用 viper 从 config.yaml 加载，Go 侧仅兜底默认值 | P0 | pkg/config | P1-001 完成 | `go build ./pkg/config/` 通过；加载 config.yaml 不 panic | ✅ |
| P1-003 | domain 接口定义 | 定义 domain.Agent、domain.Memory、domain.Persona、domain.Plugin、domain.Storage、domain.Control 六个核心接口，零外部 import | P0 | internal/domain | P1-001 完成 | 每个接口 1-3 个方法签名，仅依赖标准库和 domain/entity；`go build ./internal/domain/` 通过 | ✅ |
| P1-004 | domain 实体定义 | 定义 entity.Message、entity.Event、entity.MemberProfile、entity.GroupProfile、entity.Persona 等公共结构体 | P0 | internal/domain/entity | P1-001 完成 | 实体字段对齐架构文档 4、7、9 节；纯 struct 无方法限制 | ✅ |
| P1-005 | infra 空壳 | 为每个 domain 接口创建 stub 实现：返回 nil 或 error，放置于 internal/infra/{ai,sqlite,onebot,plugin_so,plugin_exe}/ | P0 | internal/infra | P1-003 完成 | 每个包至少一个文件实现对应接口；`go build ./internal/infra/...` 通过 | ✅ |
| P1-006 | service 编排框架 | 创建各 service 包的构造函数，接收 domain 接口依赖并持有；方法体返回 nil 或 error stub | P0 | internal/service | P1-003、P1-005 完成 | 每个 service 构造函数可注入 stub 实现；`go build ./internal/service/...` 通过 | ✅ |
| P1-007 | handler 空壳 | 创建 message.go 和 notice.go，持有 service 引用，方法 stub | P0 | internal/handler | P1-006 完成 | `go build ./internal/handler/` 通过 | ✅ |
| P1-008 | main.go 组装 | 在 cmd/bot/main.go 中完成：加载配置 → 创建 infra stub → 注入 service → 注入 handler → `select{}` 阻塞（不实际连接任何服务） | P0 | cmd/bot | P1-001～007 全部完成 | `go build ./cmd/bot/` 通过；`go vet ./...` 无警告；可编译出空骨架 | ✅ |

---

## 第二阶段｜基础设施接入

目标：ZeroBot 连通 NapCat 可收发消息，eino Agent 可调用 LLM，SQLite 可读写。

| 任务编号 | 任务名 | 内容 | 优先级 | 涉及模块 | 启动条件 | 验收标准 | 状态 |
|---|---------|------|:---:|------|------|------|:--:|
| P2-001 | SQLite 存储层 | 实现 domain.Storage 接口：建表（8 张表：messages、group_profile、group_jargon、member_profile、member_facts、persona、bot_state、plugin_config）、CRUD；启动时自动建表 + 插入默认人格（注：plugin_config 已移除——插件配置不落库，由插件自持） | P0 | infra/sqlite | P1 全部完成 | 可写入/查询 messages；默认人格 groupid=0 自动插入 | ✅ |
| P2-002 | ZeroBot 连接层 | 实现 OneBot WebSocket 客户端，连接 NapCat，接收原始事件 → 转为 domain.Event → 交给 handler | P0 | infra/onebot | P1 全部完成 | bot 启动后连上 NapCat，能收到群消息事件并打印日志 | ✅ |
| P2-003 | 消息管线中间件 | 实现中间件链（日志 → 限流 → 敏感词过滤），在 event service 中编织 | P0 | service/event | P2-002 完成 | 每条消息有日志输出；限流超限丢弃；敏感词命中拦截且记录 | ✅ |
| P2-004 | eino Agent 接入 | 实现 domain.Agent 接口，封装 eino ChatModelAgent，支持 tool calling | P0 | infra/ai | P1 全部完成 | 传入简单 prompt 可收到 LLM 文本回复 | ✅ |

> 附加交付（P2-003 里程碑内）：敏感词实装为 Aho-Corasick 自动机（`pkg/ahocorasick`，大小写不敏感、返回最早命中词且保留配置原大小写）；敏感词经 `middleware.sensitive_words` 配置；命中返回 `entity.ErrSensitiveWord`（携带命中词），连接层回复「我拒绝回答」。

---

## 第三阶段｜记忆系统

目标：上下文窗口滚动、画像按需加载缓存、摘要压缩流水线。

| 任务编号 | 任务名 | 内容 | 优先级 | 涉及模块 | 启动条件 | 验收标准 | 状态 |
|---|---------|------|:---:|------|------|------|:--:|
| P3-001 | 上下文窗口 | 实现 ring buffer 窗口：初始 20 轮、上限 100 轮；消息自动追加；窗口满触发压缩信号 | P0 | service/memory | P2-001、P2-002 | 群聊消息持续追加窗口；达到 100 轮时返回压缩触发信号 | ✅ |
| P3-002 | 画像加载与缓存 | 实现群聊个人画像和群画像的按需加载 + 内存缓存 + 延迟淘汰（N 轮后移除）；非窗口人物不加载 | P0 | service/memory + infra/sqlite | P3-001、P2-001 | 窗口中人物画像在首次出现时加载到缓存；消失后延迟 N 轮淘汰 | ✅ |
| P3-003 | 窗口压缩策略 | 实现一级压缩（LLM 摘要 + 关键词提取）、二级压缩（多摘要融合）、摘要淘汰（FIFO）；摘要热链存内存，被淘汰/被融合覆盖的摘要落库归档（conversation_summary 表），重启回灌热链底 | P0 | service/memory + infra/sqlite | P3-001、P2-004 | 100 轮触发摘要生成；多摘要达到上限后二次融合；摘要总数有上限；重启后回灌长程摘要 | ✅ |
| P3-004 | 记忆更新闭环 | 实现 eino Tool：store_fact、learn_jargon 等，Agent 对话中自行调用更新 SQLite | P1 | infra/ai/tools | P3-002、P2-004 | Agent 在对话中能通过 tool calling 存储事实；黑话学习标记待确认状态 | ✅ |
| P3-005 | 数据模型变更（P4-001 前置） | 移除 member_profile 表（无写入者/消费者的空壳画像）；member_facts 承担私聊+群聊成员记忆（group_id 空=私聊）；persona 表重构为「人格模板」：删 userid/groupid/extend，加 agent（人格选择 agent，UNIQUE(agent)）/name/system_prompt；开发期直接改 001 schema + 删本地 dev 库（不追加 drop 迁移）；联动 Storage/entity/ProfileCache/seed/测试 | P0 | infra/sqlite + service/memory + domain | P2-001、P3-002、P3-004 | 无 member_profile 残留；persona 新 schema 正确；store_fact 私聊/群聊均正确落库 | ✅ |

---

## 第四阶段｜人格与插件

目标：人格模板化（DB persona 表）、子进程插件动态加载运行。

> 设计变更（P4-001 定案，迭代）：人格改为 **DB 人格模板、人格选择 agent**（persona 表加 agent 绑定字段，
> 移除 userid/groupid/extend，见架构 §7）；member_profile 表移除（成员上下文由 member_facts 承担，
> 私聊/群聊经 group_id 区分）。开发期直接改 001 schema（原 002/003 迁移已并入 001）+ 删本地 dev 库，
> 不追加 drop 迁移；变更由第四阶段前的 **P3-005** 处理，再进入 P4-001。
>
> 设计变更（P4-002 前置，Windows 约束）：原「.so 插件」主方案**废弃**（Go `plugin` 包仅支持
> Linux/FreeBSD/macOS——Windows 不可用、禁交叉编译；且无卸载 API 非真热、同进程无隔离），
> 插件统一为**子进程 stdio 通信**，原 P4-003「exe 子进程」机制提升为主方案，**P4-002/P4-003 合并**
> （见架构 §8）。选型**定案：HashiCorp go-plugin（net/rpc 变体）**。插件遵循自定义**指令集协议**
> （返回结构化 Reply + Actions，见架构 §8.6）；**本期只定义协议 + 宿主校验，不执行**——回复发送归
> P6-002（B-003），群管理动作执行归 B-015（护栏）。`infra/plugin_so` stub 随本任务删除。

| 任务编号 | 任务名 | 内容 | 优先级 | 涉及模块 | 启动条件 | 验收标准 | 状态 |
|---|---------|------|:---:|------|------|------|:--:|
| P4-001 | 人格系统 | 按 cfg.Agent.Name 从 persona 表加载人格模板（GetPersonaByAgent），其 system_prompt 经 Instruction 注入 Agent；默认 agent 无模板则 seed 默认模板；兜底链：模板 → config.agent.system_prompt → DefaultSystemPrompt（注：Instruction 注入已由 P6-001 修订为组装注入，见 CLAUDE.md §5.6） | P0 | infra/ai + infra/sqlite | P3-005、P2-004 | 启动按 agent 名加载模板生效；无模板兜底默认人设 | ✅ |
| P4-002 | 子进程插件加载（吸收原 P4-003） | 定义插件**指令集协议**（entity.PluginRequest/PluginResult + infra/plugin_exe go-plugin RPC 接线，见架构 §8.6）+ 插件发现/命令路由（service/plugin，plugin.json）+ event service 命令分支（/开头 → 分发 → 校验 Result 记录，不发送；回复发送已由 P6-002 补齐，见 P6-002 行） | P0 | domain/entity + infra/plugin_exe + service/plugin + service/event + cmd/bot | P1 全部 | 协议类型 + Validate 单测全绿；示例插件经 plugin.json 发现并拉起，命令匹配返回结构化 Result，宿主校验通过并记录（不执行回复/动作） | ✅ |
| P4-003 | ~~exe 插件加载（补充）~~ | 已并入 P4-002（原「启动 exe → stdin JSON → 读 stdout 响应」机制提升为主方案，见上方设计变更） | - | infra/plugin_exe | - | - | - |

---

## 第五阶段｜触发控制

目标：mention/auto 双模式切换，精力/冷却/连续回复规则生效。

| 任务编号 | 任务名 | 内容 | 优先级 | 涉及模块 | 启动条件 | 验收标准 | 状态 |
|---|---------|------|:---:|------|------|------|:--:|
| P5-001 | 触发模式 | 实现 mention（仅 @/私聊回复）和 auto（AI 自主判断）模式，每个群可独立配置 | P0 | service/control | P2-002、P2-004 | mention 模式只有被 @ 才回复；auto 模式可通过预检后自主回复 | ✅ |
| P5-002 | 状态规则 | 实现精力值（消耗/恢复）、冷却时间、连续回复上限、时段控制、短消息忽略；纯规则层，不调 LLM | P0 | service/control | P5-001 完成 | 精力低于阈值不主动说话；连续 N 句后强制冷却；深夜静默 | ✅ |

---

## 第六阶段｜联调验收

目标：完整消息链路跑通，bot 能在群里正常对话。

| 任务编号 | 任务名 | 内容 | 优先级 | 涉及模块 | 启动条件 | 验收标准 | 状态 |
|---|---------|------|:---:|------|------|------|:--:|
| P6-001 | Prompt 组装联调 | 确认人格（persona 模板）→ 会话画像（群画像 + 窗口内成员事实 member_facts 各 N 条）→ 压缩摘要 → 窗口 → 当前消息的 prompt 顺序正确。落地能力：注入上限（`llm.prompt` config：每成员事实条数/黑话条数/描述预算）、图片描述写回（`Storage.UpdateMessageParts`）、`Message.ForLLM()` 文本视图（压缩共用）、describer 缓存 + 失败冷却、at→text 组装转文本；persona 并入组装（BuildMessages 现查 persona 表，改库即时生效，取代 Instruction 注入）；事件管线接线归 P6-002 | P0 | service/memory + infra/ai + infra/sqlite + pkg/config + entity | P3-003、P4-001 | 生成 prompt 格式符合架构文档第 6 节 | ✅ |
| P6-002 | 完整消息链路 | 端到端：收到群消息 → 中间件 → 触发判断 → 拼 prompt → Agent 推理 → 回复（agent service 收 `Generate` 返回值经 ctx 内 `domain.Sender` 直接发送，机制见 B-003）→ 记忆更新 → 窗口追加。落地：B-003（`domain.Sender` + matcher 注入 + onebot `replyToChain` 转 `message.ReplyWithMessage`/`At`，`ctx.SendChain`）、B-017（插件回复经 Sender 执行，群动作仍归 B-015）、B-038（OnReplied 移至发送成功）、B-040（`GetWindow` 深拷贝 + `BackfillParts` 安全回填，无跨 LLM 阻塞、常规路径零冗余落库）、bot 回复合成 `self:` MessageID（规避空串冲突）、Agent 回复群聊统一 @ 触发者（mention 与 auto 一致，不引用，避免引用预览带出 @bot）；P6 联调昵称注入（entity.Message.SenderName：convert 群名片优先回落昵称、bot 自身回复由 event 填 botName → speakerText/画像成员事实昵称优先、回落 QQ 号，纯内存不落库） | P0 | 全部 | 前五阶段全部完成 | bot 在群聊中被 @ 能正常回复；记忆正常更新；摘要正常生成 | ✅ |
| P6-003 | 稳定性验证 | 连续运行数小时，检查内存泄漏、goroutine 泄漏、SQLite 文件增长、API 调用频率（P6-003-1～P6-003-3 全量落地，见 `docs/stability-governance-plan.md`：全仓有界缓存与 `image_cache` 原子清理、记忆压缩停机排空、`cmd/bot/stability_test.go` 双层压测） | P1 | 全部 | P6-002 完成 | 内存不持续增长；goroutine 不泄漏；API 调用不超过限制 | ✅ |
| P6-004 | 插件 SDK 抽取（方案 A） | 把插件协议 wire 类型与 go-plugin 接线抽为独立 module `github.com/plumebot/plumebot-sdk`（`plumebot-sdk/entity` 协议类型 + `plumebot-sdk/plugin` `Serve`/`NewClient`，已发布为远程依赖 v0.1.0）；宿主 `internal/domain/entity` 协议类型改类型别名 + `ValidatePluginResult` 转发；删除 `internal/infra/plugin_exe`；`cmd/bot` 直接用 SDK `NewClient`；示例插件改为只依赖 SDK（第三方可独立编写插件，不 import 宿主 internal） | P1 | plumebot-sdk + domain/entity + cmd/bot + plugins/example | P4-002 完成 | 宿主 build/vet 通过；plumebot-sdk entity/plugin 单测全绿（含 go-plugin 子进程往返）；示例插件经 SDK 编译并往返可用 | ✅ |
| P6-005 | 主动历史记忆召回（混合 RAG） | Agent `recall_memory` tool；SQLite FTS5 trigram + 可选 OpenAI 兼容 embedding / BLOB cosine 精确排序；原始消息与归档摘要同权，RRF/去重/时间范围/候选限制；004 迁移显式 `session_key`、源版本与派生索引；私聊仅当前用户，群聊另含当前成员私聊（成员列表失败 fail-closed 到本群并标记 partial）；Eino 工具中间件集中在 `internal/infra/ai/toolmiddleware`，覆盖普通/流式/增强 endpoint：按 call_id 记录单次调用终态（含未知工具名兜底）并携带 trace_id，不记参数/结果正文；输出预算默认 2500/4000 单次与 6000 单轮字符预算；`cmd/bot` 注入与索引 worker 生命周期；文档记录外部 embedding 隐私、费用及旧私聊 bot 回复归属缺口 | P1 | domain + service/memory + infra/ai + infra/sqlite + infra/onebot + cmd/bot + pkg/config | P6-002 完成 | 无 embedding 配置时只查本地 FTS；SQLite/服务/工具/中间件单测覆盖隔离、短中文、余弦、版本、时间、预算；全量 build/vet/test 通过 | ✅ |

P6-005 召回优化（B-055、B-056）：工具终态按 `turn_id` 记录检索路径和结果；取消混排，向量/关键词互斥且失败不兜回关键词；005 迁移增加会话切块和后台第二代索引，待就绪原子切换，原始消息和摘要不改。离线固定样例通过旧代与新版对照：一条跨消息问题的 Top 3 证据由 0/1 到 1/1，另一个无答案样例保持空结果。真实模型质量和阈值实测留 B-057。

---

## 第七阶段｜管理后端

目标：把 web 服务从仅 `GET /ping` 存活探针升级为**配置管理控制台**——管理员经浏览器访问简易前端页，对 **SQLite 中与 bot 行为相关的配置**做读取/修改，落地鉴权（JWT）、每配置独立接口、读写校验、DB 管理员账号（首次注册）。
完整设计见 **`docs/admin-web-api-plan.md`**（已评审定案）。管理面覆盖：`group_config`、`persona`、`group_profile`（写后缓存失效）、`group_jargon`（审核流）、`member_facts`、`bot_state`（只读）；`config.yaml` 全局参数不做热更新。

| 任务编号 | 任务名 | 内容 | 优先级 | 涉及模块 | 启动条件 | 验收标准 | 状态 |
|---|---------|------|:---:|------|------|------|:--:|
| P7-001 | 管理配置 API（gin + golang-jwt + service/admin + pkg/jwt + 简易前端页） | 落地计划书 §4～§10 全部设计，实现路径（一次一个子任务）：① `003_admin_user.sql` + Storage/entity 扩展 + sqlite 实现；② `pkg/jwt` + `handler/web` auth 中间件 + 注册/登录/改密流（含首账号注册门控）；③ `service/admin` 各配置域读写 + 群画像缓存失效 + fail-fast 校验；④ `handler/web` 路由 + 单页前端 + `admin` 段 config + main 注入（端口 9321~10024 被占用逐次 +1）；⑤ 测试补全 | P0 | handler/web + service/admin + pkg/jwt + domain + infra/sqlite + pkg/config + cmd/bot | 第六阶段完成 | `admin.enabled=true` 时浏览器可访问首页 → 无账号先注册、已有账号注册被拒 → 登录 → 群配置/人格/群画像（缓存失效断言）/黑话/成员事实/运行态读写与只读生效、端口递增、改密生效、鉴权拦截、单测全绿 | ✅ |
| P7-002 | 网页日志浏览（trace_id 机制 + infra/logfile + service/log + handler/web + 前端 tab） | ① **trace_id 注入**：`pkg/logger` 新增 `Context/From`（ctx 注入派生 logger，未注入回退全局）+ `Dir()`；`handler/web.withClientIP` 注入 trace_id=客户端 IP，`infra/onebot` 消息入口注入 `group:<群号>`/`private:<QQ号>`；入口行/结局行/群管理审计/模型度量/记忆工具审计/admin 审计改经 `logger.From(ctx)` 输出；② **infra/logfile**（纯标准库零依赖）：目录构造注入，读 zap JSON 日志与 lumberjack 备份（`error` 语义含 `fatal.log`；gin.log 文本不纳入），按 mtime 降序扫描 + 文件内倒序 + ts 稳定排序切页 + 损坏行跳过；③ **domain**：`LogReader` 接口 + `entity.LogQuery`/`LogEntry`/`LogPage`（取代初稿的 8 个无返回值方法；domain 只放接口，数据结构归 entity）；④ **service/log**（logsvc）：limit 缺省 200/上限 1000 归一；⑤ **handler/web**：`GET /api/v1/logs`（levels/trace_id/begin/end/limit/offset，非法参数 400），依赖 logsvc 不依赖 admin；⑥ **全接口限流**：`apiLimiter`（10/s、burst 30）挂全部已鉴权路由；⑦ **前端**：日志 tab（四等级开关只切渲染 + 前端缓存，刷新才查询，trace_id 可点击过滤）；⑧ 文档与台账同步 | P0 | pkg/logger + domain + infra/logfile + infra/onebot/ai + service/log + service/event + service/admin + handler/web + cmd/bot | P7-001 完成 | 日志 tab 可按等级/时间/trace_id 组合筛选并分页；开关抖动不触发请求；QQ 会话可按 trace_id 串联入口行→结局行→模型调用；error 视图含 fatal；单测（logfile / logsvc / handler / logger）全绿 | ✅ |
| P7-003 | 对话历史只读浏览（会话窗口查看 + 顶栏折叠 + 移动适配） | 管理前端新增「对话历史」只读栏目：后端 **domain.Memory.ListSessions** + Window 实现（sync.Map 遍历排序）+ MemoryService 转发 + **service/admin** 只读（`windowReader` 消费者侧接口注入）`ListSessions`/`GetSessionWindow`（`is_self` 依 `self:` 前缀判断、`sender` 展示名优先回落 QQ 号、`ForLLM` 视图含图片描述）+ **handler/web** `GET /api/v1/sessions` 与 `GET /api/v1/sessions/:session_key/window`（只读不进审计、未知会话返空 items 非 404、会话键 URL 编码）；前端聊天气泡 tab（活跃会话下拉 + 手动输入、bot(self) 居右、首字色块头像、媒体占位标签、空态提示、
窗口展示分页「首屏最新一页 + 加载更早」）；同一改动内：**顶栏导航折叠**（主行 + 「更多 ▾」收纳人格/运行态/改密）+ **移动端适配**（768px 汉堡抽屉、.row 单列、表格横滚容器 tbl-wrap、#app-msg 收窄）；体积约束达标（index.html ~44KB，维持单文件 go:embed）；删除语义记 **B-048** 待定案 | P0 | handler/web + service/admin + service/memory + domain + docs/roadmap | P7-002 完成 | 会话列表/窗口查看/空态/私聊会话键 URL 编码/鉴权拦截全部通过；admin/memory/web 单测 + `-race` 全绿；浏览器核对下拉与手输、手机宽度下抽屉与单列布局、折叠后主行不溢出 | ✅ |

---

## 第八阶段｜自动更新与发布

目标：实现基于 GitHub Actions（`main` 分支）的多平台交叉发布、带兜底加速的在线自更新与优雅重启、以及更新后首次启动 `config.yaml` 按需无损补全。
完整设计见 **`docs/auto-update-plan.md`**（已评审定案）。

| 任务编号 | 任务名 | 内容 | 优先级 | 涉及模块 | 启动条件 | 验收标准 | 状态 |
|---|---------|------|:---:|------|------|------|:--:|
| P8-001 | 版本元数据与 CI 多平台发布 | `pkg/version`（`ldflags` 注入 `Version`/`Commit`/`BuildTime` + SemVer 比较）+ `cmd/bot` `--version`/`--check-config` 标志 + `.github/workflows/release.yml`（`v*` tag 触发且强校验提交位于 `origin/main` 分支，测试门禁通过后交叉构建 `linux/windows × amd64/arm64` 压缩包，并生成 `checksums.txt` 与 `manifest.json`） | P0 | pkg/version + cmd/bot + .github/workflows | 第七阶段完成 | `--version` / `--check-config` 只读干跑正常；`ldflags` 注入生效；workflow 覆盖 4 平台压缩包 + 校验清单 + `main` 分支祖先校验 | ✅ |
| P8-002 | 配置校验与更新后首启按需补全 | `pkg/config` 新增 `update` 段（`enabled`/`repo`/`proxy_url`/`mirrors`/`allow_prerelease`，遵守 B-006 双处同步）+ `data/.update_pending` 标记门控 + 基于 `gopkg.in/yaml.v3` `yaml.Node` 的 AST 格式校验与缺失必要字段无损补全（保留注释、严禁回写 env 覆盖值、`.bak` 备份原子写盘）+ 硬必填校验 + 单测 | P0 | pkg/config | P8-001 完成 | 普通启动不改 `config.yaml`；带更新标记时仅补缺失必要字段并保留注释且不泄露密钥；损坏 YAML 报错不覆写；单测全绿 | ✅ |
| P8-003 | 自更新引擎与跨平台优雅重启 | `domain.UpdateProvider`/`UpdateService` 与纯实体 + `infra/updater`（直连/代理/镜像两阶段回退、SHA256 校验、防 Zip Slip 解压、子进程预检、Windows `.old` 重命名回滚与 `CREATE_NEW_CONSOLE` 拉起 / Linux 原子覆盖与 `syscall.Exec`）+ `service/update`（5 分钟缓存、仅升不降过滤、异步状态机、并发互斥锁）+ `cmd/bot/main.go` 优雅关闭重启链路与起始端口短重试 + 单测 | P0 | domain + infra/updater + service/update + cmd/bot | P8-001、P8-002 完成 | 单测覆盖 SemVer 仅升不降、API 失败切镜像、`dev` 禁更新、SHA256 校验、Zip Slip 防护、Windows 两步替换回滚；优雅重启不孤儿进程且端口不漂移 | ✅ |
| P8-004 | 管理后端更新 API 与前端系统更新页 | `handler/web/handler_system.go` + `dto/request` & `dto/response` 挂载 `/api/v1/system/{version,releases,update,update/status}`（JWT 鉴权 + 审计 + 代理凭证脱敏）+ `static/index.html`「系统更新」页（版本展示、检查与选择新版本、进度条轮询、`/ping` 重启探测与自动刷新）+ `httptest` 单测 | P0 | handler/web + service/update | P8-003 完成 | 未鉴权 4011；并发/禁用/非法版本错误码正确；前端可查版本、选新版本、看进度并在重启后自动重连刷新；全量 `go build/vet/test` 全绿 | ✅ |

---

## 第九阶段｜多平台连接器与 QQ 官方机器人接入

目标：引入可插拔 `domain.Connector` 连接器抽象与 `agent_platform` 绑定表，在零改动核心业务/AI 工具/存储架构的前提下，轻量自封装接入腾讯 QQ 官方机器人（OpenAPI v2 + WebSocket 长连接），并预留微信连接器同构演进路径。
完整设计见 **`docs/qqbot-plan.md`**（已评审定案）。

| 任务编号 | 任务名 | 内容 | 优先级 | 涉及模块 | 启动条件 | 验收标准 | 状态 |
|---|---------|------|:---:|------|------|------|:--:|
| P9-001 | 连接器接口与 `agent_platform` 绑定存储 | 定义 `domain.Connector`（内嵌 `SessionContextProvider`）与纯实体 `entity.AgentPlatform`；扩展 `domain.Storage` 绑定读写与 `DeleteAllPluginSchedules` 方法；新增 `007_agent_platform.sql` 迁移（含非空 `CHECK`）与 `sqlite/agent_platform.go`（非空校验 + SQL 常量入 `queries.go`）及单测 | P0 | domain + infra/sqlite | 第八阶段完成 | `007` 迁移幂等且拦截空白键值；`Get/Upsert/ListAgentPlatform` 与 `DeleteAllPluginSchedules` 单测全覆盖；`domain` 零外部依赖；`go build/vet/test` 通过 | ✅ |
| P9-002 | 配置扩展、CLI 绑定切换与 `onebot` 可插拔接线 | `pkg/config` 新增 `bot.platform` 与 `qqbot` 段（`PLUMEBOT_QQBOT_*` 环境变量覆盖、两阶段 `Validate`、更新后 AST 补全，B-006 双处同步）；新增 `infra/onebot/connector.go` 薄包装（`BindHandlers` 两阶段解耦 `SelfID` 注入顺序，零数值范围拦截，既有文件 0 修改）；`cmd/bot` 实现连接器注册表、按 `cfg.Agent.Name` 查/seed `agent_platform`、有序排空优雅关闭与 `--bind-platform` CLI 标志（切换绑定平台时自动清理未执行 `plugin_schedules`）及单测 | P0 | pkg/config + infra/onebot + cmd/bot | P9-001 完成 | 存量配置无感 seed 为 `onebot` 并保留既有定时计划；切换平台自动清空未执行 `plugin_schedules`（同平台重复绑定不误清）；两阶段装配无循环依赖；`--check-config` 与 `--bind-platform` 正常；`onebot` 既有代码与单测零改动全绿 | ✅ |
| P9-003 | `infra/qqbot` 通信底座与 11 位数字持久化映射 | 新增 `internal/infra/qqbot`：`migrations/001_id_map.sql` + `idmap.go`（`80000000001` 起点、并发缓存、双向查询）；`token.go`（`getAppAccessToken` 提前 60s 续期与 `401` 重刷）；`openapi.go`（正式/沙箱 REST v2 客户端）；`ws.go`（Gateway `op=10/2/0/1/11/6/7/9`、`READY` 同步记录 `session_id` 与 `d.user.id`、`IntentGroupAndC2C 1<<25`、异步派发、`ctx` 取消排空在途 Worker 退出）及本地 mock 单测 | P0 | infra/qqbot | P9-001 完成 | 零新增第三方依赖；`idmap` 并发去重与重启不回退序列号；`httptest` 与本地 WS 服务端覆盖鉴权、心跳、`READY`、`Resume`、`InvalidSession` 与 Worker 排空后关闭 | ✅ |
| P9-004 | `infra/qqbot` 业务收发适配闭合与主程序注册启用 | 实现 `convert.go`（`GROUP_AT_MESSAGE_CREATE` / `GROUP_MESSAGE_CREATE` / `C2C_MESSAGE_CREATE`、昵称优先提取、前导空格剥离、`app_id`+`READY.user.id` 双标识 `@bot` 自识别与图片附件提取）、`sender.go`（被动 `msg_id`+`msg_seq`、限流/敏感词固定文案回复、主动发送护栏、两步传图、`未备案外链` 点号转义重试）、`group_manager.go`、`group_member.go` 与 `qqbot.go`；`cmd/bot` 注册 `"qqbot"` 与 `--lookup-qqbot-id` 及端到端单测 | P0 | infra/qqbot + cmd/bot | P9-002、P9-003 完成 | 消息进出对核心层零前缀穿透；双标识 `@bot` 自识别、被动/主动/发图/外链重试/权限降级单测全绿；`go build/vet/test -race` 全绿 | ✅ |
| P9-005 | 平台连接配置入库、平台绑定 API 与优雅重启 API | ① `008_platform_configs.sql` 持久化 `onebot`/`qqbot` 连接配置（首启从原始 `config.yaml` 无感 Seed、env 最高优叠加且不落库、`cmd/bot` 启动读取接线）；② `domain.Admin` / `service/admin` / `handler/web` 增加 `/api/v1/platforms/configs`（密钥脱敏、留空保留原值、`clear_*` 清空与就绪校验）与 `/api/v1/agent-platforms`（平台变更同步清理未执行 `plugin_schedules`）；③ `domain.UpdateService.RequestRestart` / `POST /api/v1/system/restart`（与在线更新互斥、审计后延迟触发 `restartCh` 优雅重启）；第九阶段内前端页面保持 0 改动 | P1 | domain + infra/sqlite + pkg/config + cmd/bot + service/admin + service/update + handler/web | P9-001、P9-004 完成 | 未鉴权 4011；密钥掩码零明文泄露且 env 不落库；非法平台/URL 返回 4001；平台变更自动清理待执行计划并返回 `cleared_schedules`、同平台更新不误清；更新中触发重启返回 4091；`httptest` 单测与全量检查通过 | ✅ |

---

## 第十阶段｜多 Agent 管理、LLM 配置入库与管理控制台

目标：将 LLM 模型端点池、全局向量设置与多智能体配置（含模型、温度、预算、启用工具与绑定关系）迁入 SQLite 数据库，实现同平台免重启热重载，并将管理控制台升级为延续 Angel White 视觉语言的一体化「智能体与人格」及「模型与平台」管理界面。
完整设计见 **`docs/agent-llm-admin-plan.md`**（已评审定案）。

| 任务编号 | 任务名 | 内容 | 优先级 | 涉及模块 | 启动条件 | 验收标准 | 状态 |
|---|---------|------|:---:|------|------|------|:--:|
| P10-001 | LLM 模型池与多 Agent 存储底座 + 首启无感迁移 | ① 新增 `009_agents_and_llm.sql`（`llm_models`、`llm_settings` 单行全局表、`agents` 主表及 `idx_agents_single_active` 部分唯一索引）；② 实现单条 `LEFT JOIN` 聚合查询（一次查询取齐 `agents`+`persona`+`agent_platform`，无 N+1 查询）与单事务 CRUD（模型被引用禁删、活跃 Agent 禁删、激活切换跨平台清理 `plugin_schedules`）；③ 启动期从原始未叠加 env 的 `config.yaml` 自动 Seed（`PLUMEBOT_APIKEY_*` 绝不落库）、`cmd/bot` 按 DB 活跃 Agent 与模型池装配、`--bind-platform` 适配活跃 Agent、`pkg/config/validate.go` 兼容纯 DB 托管场景 | P0 | domain + infra/sqlite + pkg/config + cmd/bot | 第九阶段完成 | 迁移幂等且 `idx_agents_single_active` 强约束全局唯一活跃；老配置无感 Seed 且 env 密钥不落库；被引用模型与活跃 Agent 删除返回 `ErrConflict`；`LEFT JOIN` 聚合与 CLI/Validate 单测及全量检查通过 | ✅ |
| P10-002 | LLM 与多 Agent 管理 API + 同平台运行时热重载 | ① 在 `domain` 定义消费侧接口 `AgentRuntimeReloader`（`ReloadActiveAgent`），在 `cmd/bot` 以并发安全代理包装 `EinoAgent` / `EinoSummarizer` 及 `MemoryService.UpdateAgentRuntime`（视觉模型未变保留描述缓存；先验构建失败不污染线上实例）；② 扩展 `domain.Admin` / `service/admin` / `handler/web` 实现 `/api/v1/llm/models`（掩码脱敏与热重载联动）、`/api/v1/llm/settings`（附带 `available_tools` 清单，改 `timeout_seconds` 热重载、改向量配置返回 `restart_required`）及 `/api/v1/agents`（增删改与 `PUT /:name/activate`：同平台即时热切换免重启、跨平台清定时计划并返回 `restart_required: true`），保留 `/api/v1/personas` 兼容 | P0 | domain + service/admin + service/memory + handler/web + cmd/bot | P10-001 完成 | 密钥零明文泄露；改活跃 Agent 模型/温度/工具及同平台切 Agent 即时生效且构建失败自动回滚保护；跨平台切 Agent 清理定时计划并标 `restart_required: true`；`httptest` + `-race` 全绿 | ✅ |
| P10-003 | Angel White 前端控制台（智能体与人格 + 模型与平台 + 一键重启） | ① 严格延续 Angel White / Seraph Orrery 视觉风格与响应式规范（零外部 UI 库），在「行为与灵魂 · ANIMA」下将 `PersonaTab.vue` 升级为一体化「智能体与人格」页（Agent 卡片矩阵、当前生效标识、新建/激活/删除及四段式同页编辑：人设 + 模型预算 + 工具开关 + 平台绑定）；② 在「系统 · SYSTEMA」下新增「模型与平台」Tab（模型端点池管理、全局推理/向量设置、`OneBot` & `QQ 官方机器人` 连接凭证脱敏配置）；③ 接入全局需重启提示横幅与「立即优雅重启」闭环（复用 `/ping` 探活自动重连刷新），同步 `SystemTab.vue` 重启按钮、`OraclePalette` 神谕索引及文档台账 | P0 | web + docs | P10-002 完成 | `npm run build` 零错误；移动端 768px 布局与深浅天穹相位正常；前端完整走通新增/激活 Agent、配置模型/工具/平台凭证、热生效与一键重启重连刷新闭环；全量后端与文档校验通过 | ✅ |

---

## 第十一阶段｜后台索引、存储瘦身与通信链路性能优化

目标：消除 `recall_valid_documents` 视图 `MULTI-INDEX OR` 执行计划退化与后台每 3s 141ms 空转扫描，清理一代（Gen 1）废弃召回派生索引与过期向量并通过 `VACUUM` 缩减 SQLite 物理体积，同时消除 `PluginScheduler` 空表轮询并优化 QQBot 网关重连与凭证续期耗时。
完整设计见 **`docs/perf-optimization-plan.md`**。

| 任务编号 | 任务名 | 内容 | 优先级 | 涉及模块 | 启动条件 | 验收标准 | 状态 |
|---|---------|------|:---:|------|------|------|:--:|
| P11-001 | 召回 SQL 执行计划重构、无 BLOB 覆盖索引与旧代派生存储瘦身 | ① 新增 `011_recall_perf_and_gc.sql`：以 `CASE d.source_kind` 重建 `recall_valid_documents` 消除 `MULTI-INDEX OR`，新增无 BLOB 覆盖索引 `idx_recall_vectors_ready` 与 `idx_recall_documents_gen2`，对存量 `active_generation=2` 库即时清理一代派生数据；② 重构 `queries.go` 待建向量、切换与前台 `RecallCoverage` / `SearchRecallVectors` 查询计划；③ 新增 `ActiveRecallGeneration`、`LatestRecallVectorDimensions` 与 `PruneLegacyRecallIndex`（FTS5 `optimize` + 事务外 `VACUUM` + `PRAGMA wal_checkpoint(TRUNCATE)`） | P0 | domain + infra/sqlite | 第十阶段完成 | `EXPLAIN QUERY PLAN` 守卫单测命中 `idx_recall_documents_session_time` 与 `idx_recall_vectors_ready`（零 `MULTI-INDEX OR`）；二代清理后原始消息/摘要零损且 `.db` 文件字节数实测缩小；全量 `go build/vet/test -race ./...` 全绿 | ✅ |
| P11-002 | `RecallIndexer` 脏标记门控与事件唤醒 + `PluginScheduler` 空表零轮询 | ① 修复 `RecallIndexer` `activated` 状态机，引入 `vectorDirty` 门控、非阻塞 `Notify()` 唤醒、60s 空闲兜底、向量维数预热及二代切换宽限期后触发 `PruneLegacyRecallIndex`；② `cmd/bot` 接入消息写入与摘要归档事件唤醒；③ 新增 `NextPluginScheduleFireAt`（`ORDER BY fire_at ASC LIMIT 1`），改造 `PluginScheduler` 空表停表等待 `wakeCh` | P0 | domain + service/memory + service/event + infra/sqlite + infra/ai + cmd/bot | P11-001 完成 | 稳态空闲下 `ListPendingRecallChunkVectors`、`ActivateRecallChunks` 与 `plugin_schedules` 轮询均为 `0` 次；新消息写入与定时任务新增即时唤醒生效；全量 `go build/vet/test -race ./...` 全绿 | ✅ |
| P11-003 | QQBot 凭证后台预刷新、`/gateway` 缓存、连接池调优与台账收官 | ① `TokenSource` 新增随 `Gateway.Run` 生命周期绑定的 `ttl - 120s` 后台静默预刷新（保持 `ttl - 60s` 同步边界与既有虚拟时钟单测全绿）；② `Gateway` 缓存 `gwURL`（15m TTL，`opReconnect` 快速 `Resume` 直连，握手失败或 `!sessionHealthy` 立即失效）；③ `TokenSource`/`OpenAPIClient` 默认 HTTP `Transport` 长连接池保活调优；④ 同步 `CLAUDE.md` 与文档台账收官 | P1 | infra/qqbot + docs + CLAUDE.md | P11-002 完成 | 预刷新、`/gateway` 命中缓存与异常失效重拉单测全绿；全量 `go build/vet/test -race ./...` 与台账校验通过 | ✅ |

---

## 禁止提前实现清单

以下功能在对应阶段到达前明确不得实现：

- **第一阶段禁**: ZeroBot 连接、eino 调用、SQLite 读写、业务逻辑、中间件
- **第二阶段禁**: 窗口管理、画像缓存、压缩摘要、记忆 Tool、人格系统、插件系统、触发控制
- **第三阶段禁**: 人格系统、插件系统、触发模式
- **第四阶段禁**: 触发模式、完整联调
- **第五阶段禁**: 端到端压测

---

## 待办与遗留事项

> 各阶段交付中明确暂缓/遗留的事项，防止遗忘。完成一项即删除对应行。
>
> 「所属阶段」列标注每个遗留事项的落地阶段：`P5-001` / `P6-002` 为有明确承接任务；
> `P6` = 第六阶段内有需要时；`阶段3` = 原生多模态阶段；
> `后置` = 无固定阶段，触发条件（见「处理时机」列）满足后再排期；
> `持续` = 新增配置字段时持续履行的义务。

| 编号 | 所属阶段 | 事项 | 来源 | 处理时机 | 说明 |
|------|:---:|------|------|----------|------|
| B-006 | 持续 | 配置模板双份同步 | config 重构 | 新增配置字段时 | pkg/config/config.default.yaml 与根 config.yaml 需手动同步（config.go 注释已标明）。守卫测试 `TestRootConfigYAMLSyncedWithDefault` 已移除（本地根 config.yaml 含真实密钥/个性化值，易与模板漂移），双处同步靠人工维护 |
| B-007 | 后置 | 连接级 context 传播 | P2-003 设计讨论 | ZeroBot 支持或自研连接时 | ZeroBot 无事件级 ctx，连接层传 context.Background()；service Handler 已预留 ctx 参数，未来仅需改 onebot 一处 |
| B-008 | 后置 | eino 版本升级观察 | P2-004 评审决策 | eino-ext 跟进 v0.9 后 | 当前锁定 eino v0.8.13 + eino-ext openai v0.1.13。**不升 v0.9 的理由**（原 P2-004 计划文档 §3 决策，已归档进本行）：① eino-ext 生态滞后——eino-ext main 仍 require `eino v0.7.13`，与 v0.9 schema 大改（ToolInfo 移除 Bound/InvokableRun、agent 迁 adk）组合存在编译/行为不兼容风险；② v0.9 取最终文本需 Runner + AsyncIterator 事件循环，v0.8 为薄门面（消息进、文本出），本项目不需要事件流复杂度；③ v0.9 发布太新，文档与示例几乎全是旧 API，踩坑成本高；④ 本项目需要的多模态字段（UserInputMultiContent/MessageInputImage）、tool 自动循环在 v0.8.13 全部可用且非废弃；⑤ 迁移成本可控——domain.Agent 是门面，infra/ai 内部换实现不影响上层。API 速查见 docs/eino-notes.md；待 eino-ext 跟进 v0.9 且 adk API 稳定后评估迁移 |
| B-009 | 后置 | 多模态消息模型 / 描述机制 | P2-004 范围边界 | 有需要时 | **阶段 1/2 已完成（P5 多模态修复 + 描述机制）**；**惰性装配接线已于 P6-001 完成**（BuildMessages 经 describer 惰性描述最近 N 轮 + 当前消息的图片，预算 llm.prompt，describer 内缓存 contentHash→desc）。剩余：① NapCat 图片 URL 可达性已加门控 spike（`TestSpikeNapCatImageReachable`，需真实 NapCat 复验）；② 阶段 3 原生多模态（`native_multimodal` 配置开关，默认关，字段已占位，见 B-035） |
| B-013 | 后置 | 氛围标签写入者归属 | P3-004 讨论 | 群氛围周期分析任务排期时 | `group_profile.atmosphere` 当前无写入者（P3-002 仅加载/缓存）；「氛围标签周期性 LLM 分析」（架构 §4.3）暂无任务承接。P3-004 确认黑话走 group_jargon 独立表 + 状态机，氛围标签仍留 profile（整组重写、非逐条生命周期，见架构 §4.3.1） |
| B-015 | ✅ 已完成 | AI 群管理动作 | 设计讨论（B-003 关联） | 已完成 | **已完成**：`domain.GroupManager`（`Execute(ctx, entity.GroupAction)` 统一入口，与 Sender 分离）+ per-event ctx 注入（与 Session/Sender 同构）；4 个 AI 工具 group_mute/group_unmute/group_kick/group_set_card（Desc 写清触发边界）；插件 Actions 经同一执行路径接线（dispatchCommand → GroupManager）；三道护栏集中在 onebot 实现：per-group 开关 `group_config.group_mgmt_enabled`（002 迁移，默认 1 开，0 = 显式关闭）+ 触发者/bot 管理员校验（get_group_member_info，fail-closed）+ mute 时长钳制（30 天）；动作经 `ctx.CallAction` 检查 APIResponse 反馈（封装方法吞响应不可用）；migrate() 升级为版本记录式（schema_migrations，B-034 基础设施顺带建立） |
| B-016 | 后置 | Agent 动态人格演化暂缓 | P4-001 设计决策 | 有需要时 | 人格为 DB 人格模板、人格选择 agent（persona.agent 绑定，见架构 §7），无 update_persona tool / 无运行时演化；如需 per-group 人设或 Agent 在对话中自主调整人格，届时再加工具与维度 |
| B-018 | 后置 | 插件热重载 | P4-002 范围外 | 有需要时 | plugin.json / 插件 exe 变更（mtime）→ 自动重启该插件进程（go-plugin 原生支持重启，mtime 轮询零新依赖） |
| B-019 | 后置 | 插件崩溃自动重启 + 超时策略细化 | P4-002 范围外 | 有需要时 | go-plugin 已能检测进程退出；崩溃自动重启与单次调用超时策略（当前 `infra/plugin_exe` 固定 5s）细化后置 |
| B-021 | P6 | 引用回复（reply 段）解析 | 多模态修复阶段 1 裁剪 | P6 有需要时 | 入站 `reply` 段当前**不解析**，兜底转文本占位「未知内容」（face 转表情 id 文本；forward/json/xml/music 等同为文本占位，见 infra/onebot convert.go）。引用回复是强上下文信号：支持需解析引用 `message_id`，从窗口 / SQLite 找回原文并入上下文。P6 级能力，未排期 |
| B-034 | 后置 | 版本化迁移 | 设计评审 S1 + P5-002 审查 | 生产前 | `schema_migrations` 版本化，替代全量重跑 001（解决加列不生效）。**P5-002 触发案例**：group_config 扩 10 列时原地改 001，对已存在的旧库（P5-001 时代 2 列）升级会静默失效（migrate 只 `CREATE TABLE IF NOT EXISTS` 不加列，12 列 SELECT 报错 → auto 模式对所有非 @ 群消息静默）。开发期 data/ 为空无影响；生产前必须版本化，并新增独立迁移文件用 `ALTER TABLE ... ADD COLUMN IF NOT EXISTS` 补列 |
| B-035 | 阶段3 | 阶段3 原生多模态（`native_multimodal`）+ 本地路径转 base64 | 设计评审 M4 + 多模态阶段 3 设计 | 阶段3 | `native_multimodal: true` 时 image part 直接进 ChatMessage 喂视觉模型（可选增强：读取后转描述省上下文；可能的对象存储升级后续）；`loadImageBytes` 下沉共享 helper，`ToSchema`/`partCommon` 对本地路径走 base64（默认关，不阻塞；配置字段已占位） |
| B-039 | P6 | P5-002 已知边界 | P5-002 审查 L2/L3/L4 | P6 有需要时 | ①纯图片/媒体消息 auto 模式永不触发（`PlainText()` 空 → short_message 短路，多模态启用后需豁免非 text 段）；②静默时段按服务器本地时区（群成员时区不同时窗口偏移）；③per-group 只配 `quiet_hours_start` 且等于全局 end 时静默被禁用（start==end 空段语义，建议配置侧 warn） |
| B-041 | P6 | 空 MessageID 根修（OneBot message_id=0） | P6-001 审查 BUG-2/6 | P6 有需要时 | 入站 `message_id=0` 时 `formatID` 返回 `""`，导致：SQLite `message_id=''` 行被多消息共享（描述写回错位）、窗口内多副本。P6-001 已在组装层防御（空 ID 不持久化描述 + 按位置去重）；根修在 onebot convert 对空 ID 合成唯一 ID（如时间+内容哈希），消除 `''` 行共享与窗口多副本 |
| B-042 | 持续 | 配置环境变量覆盖为「敏感/机器字段专用」 | config 重构（环境变量扩展） | 密钥迁移 / 新增环境变量时 | 原 `PLUMEBOT_API_KEY`（单点覆盖 chat_model api_key）已废弃，改为按模型条目独立：`PLUMEBOT_APIKEY_<模型名大写>`（如 name=chat → `PLUMEBOT_APIKEY_CHAT`；name 空条目不参与）；另 `bot.self_id` 支持 `PLUMEBOT_SELFID` 覆盖（与 docker-compose ACCOUNT 共用同一来源）。非通用 env 读取（无 AutomaticEnv/BindEnv）。密钥迁移时删除旧 `PLUMEBOT_API_KEY`，旧变量不再生效；环境变量/注释变更需双处同步（config.default.yaml + 根 config.yaml + CLAUDE.md §6.6） |
| B-043 | ✅ 已完成 | 插件 SDK 发布为远程 module | P6-004（SDK 抽取） | 已完成 | **已完成**：SDK 已作为远程 module `github.com/plumebot/plumebot-sdk`（v0.1.0）发布，宿主 `go.mod` 直接 require（无 replace、无仓库内子目录）；第三方 `go get github.com/plumebot/plumebot-sdk` 即可独立编写插件 |
| B-044 | ✅ 已完成 | web 健康检查 + 信号优雅关闭 | main.go 临时 gin 正式化 | 已完成 | **已完成**：`cmd/bot/main.go` 临时 `go func(){ r.Run() }()` gin 正式化为 `newWebServer`（gin.New+Recovery，仅 `GET /ping` 存活探针；硬编码 `127.0.0.1:8080` 本期不进配置；`http.Server.ListenAndServe` goroutine，启动/运行失败仅告警不拖垮 bot 核心）；`client.Run()` 改 goroutine，主流程 `signal.Notify(os.Interrupt, SIGTERM)` 阻塞等待；收到信号 → `http.Server.Shutdown`（5s 超时排空在途请求）→ return 触发既有 defer 链（pluginSvc.Close → storageInfra.Close → logger.Sync）→ 进程退出终止 ZeroBot goroutine（ZeroBot 无官方 Stop API，接受现实约束不排空 QQ 在途事件）；`signal.Stop` 恢复默认处理作二次 Ctrl+C 安全网。见架构 §16 |
| B-045 | 后置 | `group_config` 自动建行的 DELETE 语义（无「永久走全局」） | P7-001 补充（自动建行） | 需要「永久走全局」时 | 群首次被 bot 触达时按当时全局生效值自动建行（`defaultGroupConfig`，见 admin-web-api-plan.md §7.2）。后果：① 管理面 DELETE 删行**非持久**——该群下一条消息即按当时的全局值重新建行，当前无「永久回到走全局」的操作；② 建行后该群**独立于全局**，`config.yaml` 的 `control.mode` / `control.state` 变更不再影响它；③ 管理面 `configured:false`（「走全局」态）仅对该群尚未被触达时可达。需要时补：群级「跟随全局」标记（或哨兵行）以区分「管理员显式配置」与「自动快照」 |
| B-046 | ✅ 已完成 | 日志规范落地 | 日志优化计划（规范见架构 §17） | 已完成 | **已完成**：按 `docs/architecture.md` §17 日志规范补齐代码侧日志：① **消息结局账本**（新增 `service/event/outcome.go`：`Outcome` 枚举 + `logOutcome`，每条消息恰好「收到消息」入口行 + 「消息结局」结局行；入口行补 mentioned 字段；ratelimit/sensitive/respond/command 全部改写为结局行，`not_triggered`/`empty_reply`/`command_not_found` 由 Debug 升 Info，grep `消息结局` 可对账）；② **AI 调用度量**（`EinoAgent.Generate`/`EinoSummarizer.Summarize`/`MediaDescriber.Describe` 记 model/latency_ms/prompt·completion·total tokens，失败 Warn；Describe 补缓存命中/冷却命中/拉图失败 Debug 与 Warn）；③ **群管理动作审计**（`GroupManager.Execute` 统一记 group_id/actor/op/target/时长/结果，护栏拒绝与 API 失败 Warn——工具层与插件层不重复）与**记忆工具写库审计**（store_fact/learn_jargon/forget_fact 成功 Info/失败 Warn）；④ **窗口/压缩/画像**（窗口写入·读取·回填·移除 Debug、压缩成功 Info + 跳过/冷却 Debug、群画像加载/失效 Debug）；⑤ **管理后端**（web 中间件 429/401 补 Warn 带 IP、`withClientIP` 中间件经 ctx 注入来源 IP、auth 登录/注册/改密成功补 IP + 改密失败与散列错误 Warn、audit 补 IP）；⑥ **启动/存储/配置**（sqlite Open Info + 逐版本迁移 Info/Error + 已执行迁移读取失败 Warn、config 模板写入/env 覆盖变量名/加载成功 Info、main 侧摘要器·描述器构建/工具注册列表/jwt secret 生命周期 Info，main 改为先 Init 再读配置再 SetLevel）；⑦ **gin 访问日志接入 `logs/gin.log`**（`logger.GinAccessWriter()` 经抽取的 withDefaults 复用同款 lumberjack 滚动；`NewRouter`/`newWebServer` 改 `gin.LoggerWithWriter` + zap 版 Recovery，消除「避免刷屏」注释矛盾）；⑧ **logger 基建修复**（fatal.log 恒开落盘；`zl==nil` 时 Fatal 打 stderr，配置加载失败不再无声退出；新增 `SetLevel` 动态级别）；⑨ README 日志去向矩阵已同步；⑩ AI 工具调用生命周期日志集中于 `internal/infra/ai/toolmiddleware`，覆盖四类 endpoint 和未知工具名，每个已分发调用按 call_id 记一条并带 trace_id；通用日志不记参数/结果正文，记忆写入与群管理专属审计保持原位。注：结局行签名已由 P7-002 扩展为 `logOutcome(ctx, …)`（见 B-047） |
| B-047 | 后置 | 日志内容关键词检索 | 日志浏览初稿 `ListWithArg`（P7-002 范围裁剪） | 需要「按关键词搜日志正文」时 | P7-002 落地的日志浏览只支持**等级 × 时间段 × trace_id** 组合筛选——词法检索（在 msg/fields 中模糊匹配关键字）**本期明确不做**。届时需定义匹配语义（大小写、字段范围、是否需要倒排索引）与性能预算（当前实现为逐文件扫描，关键词全量扫描代价更高）。初稿的 `ListWithArg(arg string)` 形状不作约束 |
| B-048 | 后置 | 会话窗口删除语义待定案 | P7-003（对话历史） | 用户拍板后 | 「对话历史」仅只读。后续「删除」需先定案：① 仅删内存窗口条目——`RemoveByIDs` 现语义为压缩批次归档，需另加「按前端传入 message_id 从窗口移除」的入口（窗口为运行态，重启即失）；或 ② 连 SQLite `messages` 一起删——影响 Agent 记忆与摘要归档，属数据破坏。另「更早历史分页」（SQLite 全量，需先处理 B-033 私聊维度）列为后续方向。**P7-003 补充**：同一栏目已展示摘要热链（「更早的对话纪要」），删除语义若涉及窗口，则还需一并定「摘要是否可删」（`SummaryStore` 热链 + conversation_summary 归档） |
| B-049 | ✅ 已完成 | 描述缓存键的 URL 规范化兜底 | 描述缓存修复（B-027 增强） | 已完成 | **已完成**，分两层：① **根因（实机确认）**——`normalizeFileHash` 只剥 `.image/.pic` 固定后缀，而 NapCat 实机给的是 `<大写md5>.jpg`（如 `A5FF8510A27F2DD0C604078B1223D6CA.jpg`）→ 长度 36 被整体拒收 → `FileHash` 为空 → 缓存键退化为带时效签名的 `url:<原串>`、同图每轮不命中。修复：改为**剥首个点之后的全部**（命名形态不可穷举），大小写归一保持。② **兜底**——`EinoMediaDescriber.Describe` 遇「http(s) URL 且无 FileHash」时先本地拉一次字节算 md5 作键（`key_origin=fetched_md5`），字节已在手则描述直接走 base64（不依赖 provider 侧拉图，顺带规避 qpic 不可达）；失败冷却判定保持**先于预拉取**，不可达图不逐轮白付拉取。测：`TestNormalizeFileHash/实机大写jpg后缀`、`TestToParts/图片file为实机形态`、`TestEinoMediaDescriberHTTPNoFileHashFetch`、`...HTTPNoFileHashCooldown`。诊断日志：convert 首次缺 FileHash 记 Warn（带 url/file/file_md5 原值）、describer 记 key/key_origin/缓存命中·未命中/写入缓存 |
| B-050 | 后置 | 图片描述跨进程复用（image_desc 表） | 描述缓存修复（B-027 增强） | 有需要时 | `EinoMediaDescriber` 成功描述缓存为进程内存（软上限 2000，重启即清）。FileHash 已随 parts JSON 持久化，但重启后同内容新消息（新 URL、同 FileHash）仍会重复调视觉模型描述。届时加 `image_desc(file_hash PK, description, updated_at)` 表：描述成功后落库，命中 FileHash 直接复用（跨会话/跨重启）；与 B-004 的 LRU/TTL 治理一并评估 |
| B-051 | ✅ 已完成 | 管理后端契约分层合规（接口在 domain / 通信结构体在 entity / json 归 web dto） | service/admin 层架构审查 | 已完成 | **已完成**：① `domain.Admin` 接口（全部管理方法，entity 签名）+ 消费侧接口 `domain.SessionWindowReader`/`domain.GroupProfileInvalidator` 上移定义在 domain 层，`service/admin.Service` 实现接口，`handler/web` 8 个 handler 与 `NewRouter` 依赖 `domain.Admin` 而非具体类型（与其他 service→domain 接口一致）；② 通信/出参结构体 `entity.AuthResult`/`entity.SessionOverview`/`entity.SessionMessage` 入 `domain/entity`（纯结构、无 json tag）。**json 职责收口**：`entity.GroupConfig`/`entity.LogEntry`/`entity.LogPage` 的 json tag 一并移除，出参形态改由 `response.GroupConfig`（13 字段不再嵌入 entity，新增 `toGroupConfigDTO` 映射）/`response.LogEntry`/`response.LogPage` 自持（新增 `toLogEntryDTOs` 映射）——wire 键名与顺序逐一实测零变化（前端 index.html 无改动）；**唯一豁免 = `entity.ContentPart`**：`messages.parts` 列为 JSON 文本、由 `infra/sqlite` 直接 Marshal/Unmarshal，其 tag 是持久化形态约定（非 web 出参形态），已在文件头与 CLAUDE.md §5.6 标明判据「有无非 web 的序列化消费方」。wire 契约零变化（HTTP 路由/字段/包络/业务码不变），`go build/vet/test` + `-race` 全绿 |
| B-052 | 后置 | 旧私聊 bot 回复的会话归属未知 | P6-005 数据迁移边界 | 有外部可靠来源可补归属时 | 004 迁移不猜测旧私聊 `self:` 回复属于哪个用户，保留空 `session_key` 且不纳入召回；只有补到可信会话映射后才能安全回填，禁止按 bot `user_id` 扩大到所有私聊查询 |
| B-053 | 后置 | embedding 同名模型权重替换不可自动识别 | P6-005 召回模型指纹边界 | 服务端静默替换模型版本时 | `model_key` 基于 `provider/base_url/model`，启动时会从 SQLite 预热该模型已有向量维数（`SeedDimensions`）并在运行时拒绝维数漂移；服务端在同名且同维数下替换权重无法从响应判断。无论更换同维数还是不同维数的 embedding 模型，均须使用新的配置 `model`（或 `base_url`）标识生成独立向量空间（仅原名重启不会覆盖混写旧空间）；只重建派生向量，不删除原始消息/摘要 |
| B-057 | P6-005 | 真实 embedding 召回基线与阈值校准 | B-055/B-056 离线验收 | 使用者授权后，或使用本地模型和脱敏样例 | 离线测试已覆盖互斥、升级、Top 3 证据和无答案返回；尚无真实模型质量基线。对相同题集比较旧/新索引的证据命中、无答案误报和查询延迟，再按模型调整 `llm.recall_min_similarity`；不将模拟向量延迟视为线上结果。 |
| B-058 | 持续 | 版本号与 VERSION 文件同步 | 构建与发版规范 | 更新版本号 / 打 Release Tag 时 | 根目录 `VERSION` 维护当前 `vX.Y.Z` 版本号：`build.bat` 读取该文件注入 `-ldflags`（`Version`/`Commit`/`BuildTime`）并命名构建产物（`builds/bot_<version>.exe`、`builds/bot-linux_<version>`），`.github/workflows/release.yml` 强校验 `VERSION` 与 Git Tag 一致；每次更新版本号或发版打 Tag 前必须同步更新 `VERSION` |

---

## 第十二阶段｜多平台连接配置池与二维码扫描连接

> 设计文档：[multi-platform-qr-plan.md](multi-platform-qr-plan.md)

| 任务编号 | 任务名 | 内容 | 优先级 | 涉及模块 | 启动条件 | 验收标准 | 状态 |
|---|---------|------|:---:|------|------|------|:--:|
| P12-001 | 多配置池存储与无损迁移 | `013_multi_platform_configs.sql` 将 `platform_configs` 升级为 `name` 主键配置池、`agent_platform` 增加 `platform_config`/`active_platform_config`；单条 `LEFT JOIN`、引用保护禁删、按配置名隔离环境变量及启动/CLI 兼容 | P0 | `domain`、`pkg/config`、`infra/sqlite`、`cmd/bot` | 第十一阶段完成 | 旧库升级无损迁移；引用中配置禁删；按配置名环境变量不串扰 | ✅ |
| P12-002 | 配置池管理 API 与热重载判定 | `/api/v1/platforms/configs` 完整 CRUD；Agent `platform_config` 绑定与 `runtime_platform_config` 重启/清理判定升级 | P0 | `domain`、`service/admin`、`handler/web` | P12-001 完成 | 同配置切 Agent 热重载；同平台不同配置触发重启与清理计划 | ✅ |
| P12-003 | 统一扫码连接抽象与双平台适配 | 纯 Go `pkg/qrcode` 编码器；`domain.QRConnectProvider`、有界扫码会话池、QQBot `q.qq.com` + AES-256-GCM 解密、NapCat WebUI 扫码登录与 `self_id` 回填、扫码 API | P0 | `pkg/qrcode`、`domain`、`infra/qqbot`、`infra/onebot`、`service/admin`、`handler/web`、`cmd/bot` | P12-002 完成 | 本地 `httptest` 覆盖加解密、过期、取消、并发上限与密钥不回显 | ✅ |
| P12-004 | Angel White 前端控制台升级 | 新增 `QRConnectModal.vue`；升级 `NexusTab.vue` 配置池与 `PersonaTab.vue` 分组配置绑定；升级 `useRestart.js` 与 `main.css` | P0 | `web/` | P12-002、P12-003 完成 | `npm run build` 0 报错 | ✅ |
| P12-005 | 全链路联调与回归验收 | 文档同步、全仓 `go build`/`go vet`/`go test -race ./...` 与前端构建验证 | P0 | 全部 | P12-004 完成 | 全仓编译、静态检查与竞态测试全绿 | ✅ |

---

> 每个任务完成后应执行 `go build ./... && go vet ./...` 验证。
