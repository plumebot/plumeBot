# PlumeBot 第十一阶段：后台索引、存储瘦身与通信链路性能优化计划书

> 状态：**进行中（P11-001～P11-002 已完成，P11-003 待执行）**
> 日期：2026-12-02
> 关联文档：[architecture.md](architecture.md)、[roadmap.md](roadmap.md)、[CLAUDE.md](../CLAUDE.md)
> 本文档只做**性能归因、SQL 与存储瘦身设计、调度生命周期、通信链优化及分批验证规划**，不含业务代码实现。

---

## 1. 背景与线上 Trace 归因

基于 `bot-linux`（eBPF 自动插桩 `opentelemetry-ebpf-instrumentation`）导出的线上样本（共 **100 条 Trace / 100 个 Span**，覆盖 **88.02 秒**，总计耗时 **4,550.89 ms**），即使在无用户聊天与管理端请求的空闲窗口，后台仍存在显著的 SQLite 重查询与轮询噪音：

| 级别 | 操作 / 接口 (`operationName`) | 目标 / 对应位置 | 次数 | 单次最大 | P95 | 均值 | 累计耗时 (占比) |
|---|---|---|---:|---:|---:|---:|---:|
| **P0** | `SELECT recall_valid_documents recall_vectors` | SQLite `sqlListPendingRecallChunkVectors` | **28** | **158.12 ms** | 148.64 ms | **141.22 ms** | **3,954.19 ms (86.89%)** |
| **P1** | `GET /gateway` | `https://api.sgroup.qq.com/gateway` | 1 | **313.52 ms** | 313.52 ms | 313.52 ms | 313.52 ms (6.89%) |
| **P1** | `POST /app/getAppAccessToken` | `https://bots.qq.com/app/getAppAccessToken` | 1 | **201.46 ms** | 201.46 ms | 201.46 ms | 201.46 ms (4.43%) |
| **P2** | `GET /websocket` | `wss://api.sgroup.qq.com/websocket` | 1 | **41.99 ms** | 41.99 ms | 41.99 ms | 41.99 ms (0.92%) |
| **P2** | `SELECT recall_chunk_buckets ...` | SQLite `sqlListDirtyRecallChunkSources` | **28** | 2.50 ms | 1.63 ms | 1.16 ms | 32.43 ms (0.71%) |
| **P3** | `SELECT recall_index_state` | SQLite `ActivateRecallChunks` | **29** | 0.92 ms | 0.82 ms | 0.19 ms | 5.40 ms (0.12%) |
| **P3** | `SELECT plugin_schedules` | SQLite `PluginScheduler`（每 15s 连查 2 次） | **12** | 0.36 ms | 0.36 ms | 0.16 ms | 1.90 ms (0.04%) |

结合源码与 SQLite `EXPLAIN QUERY PLAN` 交叉定位，核心问题收敛为四类：

1. **`recall_valid_documents` 视图触发 `MULTI-INDEX OR` 执行计划退化（同时波及前台 `recall_memory`）**：
   - [005_recall_chunks.sql](file:///D:/vscode/VsCodeWork/plumebot/internal/infra/sqlite/migrations/005_recall_chunks.sql#L61-L76) 中视图顶层采用三路 `OR`（按 `d.source_kind` 分支），外层使用计算列 `d.index_generation = 2`（`CASE WHEN ...`）过滤；
   - SQLite 优化器展开为 `MULTI-INDEX OR` 扫描 `idx_recall_documents_source`，无法下推 `index_generation = 2`，每次都会把第一代废弃的 `source_kind='message'` 行全量扫一遍并逐行执行关联子查询，且每条分块的 `recall_document_messages + messages` 关联子查询被执行 2 遍、排序退化为 `USE TEMP B-TREE FOR ORDER BY`；
   - 前台检索 [queries.go](file:///D:/vscode/VsCodeWork/plumebot/internal/infra/sqlite/queries.go#L215-L265) 的 `sqlRecallCoverageWithVectors` 与 `sqlRecallVectorWithDimensions` 同样被 `MULTI-INDEX OR` 劫持，彻底放弃 `idx_recall_documents_session_time(session_key, event_from, id)`，单会话检索退化为全库扫描（`sqlRecallCoverageWithVectors` 甚至将视图重复展开 4 遍并触发 `messages` 全表扫描 `SCAN m`）。
2. **重启后 `Dimensions() == 0` 双倍全库扫描 + 向量溢出页扫描 + 后台无脏门控与状态机瑕疵**：
   - [embedding.go](file:///D:/vscode/VsCodeWork/plumebot/internal/infra/ai/embedding.go#L59-L63) 中 `OpenAIEmbedder.dimensions` 仅在进程内首次外部 `Embed()` 后赋值。重启后若向量均已建完，`Dimensions()` 恒为 `0`，触发 `expected(dimensions)` 子查询与主查询各跑一遍全库扫描；
   - `recall_vectors` 将数 KB 的 `vector BLOB` 与元数据同表存储且缺少无 BLOB 覆盖索引，空集扫描必须遍历全部溢出页才能确认无待建行；
   - [recall.go](file:///D:/vscode/VsCodeWork/plumebot/internal/service/memory/recall.go#L533-L590) 中 `RecallIndexer` 无脏标记门控，空闲时每 3s 仍盲扫全库；且 [recall_chunks.go](file:///D:/vscode/VsCodeWork/plumebot/internal/infra/sqlite/recall_chunks.go#L76-L87) 在 `active_generation == 2` 时返回 `switched = false`，导致 `activated` 重启后永不置真，每 3s 多查一次 `SELECT recall_index_state`。
3. **一代（Gen 1）派生索引永久滞留与数据库体积膨胀**：
   - `recall_index_state.active_generation` 单向切换至 `2`（分块索引）后，系统不再读写一代逐条索引（`source_kind IN ('message', 'summary')`），但一代遗留的 `recall_documents`、`recall_fts`、`recall_document_messages`、`recall_vectors`（每条数 KB BLOB）与 `recall_indexed_sources`，以及历史修订/切换 embedding 模型残留的过期向量永久滞留库内；
   - 仅做 `DELETE` 只会将页面挂入 SQLite 内部 `freelist` 而不会缩减磁盘文件大小，缺少 FTS5 `'optimize'` 与事务外 `VACUUM` + `PRAGMA wal_checkpoint(TRUNCATE)` 物理空间回收机制。
4. **QQBot 网关重连串行阻塞与 `PluginScheduler` 空表冗余轮询**：
   - [ws.go](file:///D:/vscode/VsCodeWork/plumebot/internal/infra/qqbot/ws.go#L294-L325) 每次重连（含 `opReconnect` 快速 `Resume`）均强制串行调用 `GET /gateway`（313.52 ms）；[token.go](file:///D:/vscode/VsCodeWork/plumebot/internal/infra/qqbot/token.go#L95-L182) 为纯被动阻塞刷新（201.46 ms）；默认 `http.DefaultTransport` 90s 空闲超时导致低频场景重复 TLS 握手；
   - [schedule.go](file:///D:/vscode/VsCodeWork/plumebot/internal/service/event/schedule.go#L313-L342) 每 15s 连续执行 `ListDuePluginSchedules` 与全表 `ListPluginSchedules`（未加 `LIMIT 1`），无任务时持续轮询并与其他后台 SQL 共同占满 97% Trace 采样配额。

---

## 2. 范围边界

### 包含
- **SQL 执行计划重构与轻量覆盖索引（`011_recall_perf_and_gc.sql` + `queries.go`）**：重建 `recall_valid_documents` 视图消除 `MULTI-INDEX OR`，新增无 BLOB 覆盖索引，重构后台待建查询与前台召回/覆盖度查询。
- **旧代派生索引清理与物理体积缩减**：仅针对可重建的召回派生表清理一代残留与废弃模型/版本向量，配合 FTS5 `'optimize'`、`VACUUM` 与 `PRAGMA wal_checkpoint(TRUNCATE)` 缩减磁盘 `.db` 与 `-wal` 体积。
- **后台轮询事件化休眠**：`RecallIndexer` 脏标记门控、`activated` 修复、维数预热与非阻塞 `Notify()` 唤醒；`PluginScheduler` 索引首行查询与空表零轮询休眠。
- **QQBot 通信链提速**：`TokenSource` 绑定网关生命周期的后台静默预刷新、`Gateway` `/gateway` URL 短 TTL 缓存与快速 `Resume` 直连、HTTP 长连接池保活调优。

### 明确不包含
- **零新增第三方依赖**（全部基于标准库与现有 `modernc.org/sqlite`）。
- **零 `config.yaml` 新增字段**（缓存 TTL、回收阈值、兜底轮询周期均以包内常量 + 构造选项注入测试控制，不膨胀配置模板）。
- **绝不触碰任何原始业务表数据**：`messages`、`conversation_summary`、`member_facts`、`group_profile`、`group_jargon`、`persona`、`agents`、`plugin_schedules`、`bot_state` 等原始数据零删除、零修改。

---

## 3. 总体优化架构与 DDD 分层边界

```mermaid
flowchart TB
    subgraph DOMAIN["internal/domain (纯接口与实体)"]
        RIS["RecallIndexStore (新增 ActiveRecallGeneration / LatestRecallVectorDimensions / PruneLegacyRecallIndex)"]
        PSS["PluginScheduleStore (新增 NextPluginScheduleFireAt)"]
    end

    subgraph SERVICE["internal/service (事件驱动与门控)"]
        IDX["service/memory: RecallIndexer (vectorDirty 门控 + Notify 唤醒 + activated 修复 + 维数缓存)"]
        SCH["service/event: PluginScheduler (首行 fire_at 查询 + 空表休眠等待 wakeCh)"]
    end

    subgraph INFRA["internal/infra (SQL 计划 / 存储瘦身 / 通信优化)"]
        SQL["infra/sqlite: 011 迁移 (CASE 视图 + 无 BLOB 覆盖索引 + 一代清理) + 事务外 VACUUM & WAL 截断"]
        AI["infra/ai: OpenAIEmbedder (SeedDimensions 预热)"]
        QQ["infra/qqbot: TokenSource (ttl-120s 后台预刷) + Gateway (gwURL 缓存) + HTTP/2 连接池"]
    end

    subgraph CMD["cmd/bot (装配接线)"]
        WIRE["main / runtime_reloader: 写入事件接入 RecallIndexer.Notify()"]
    end

    IDX --> RIS
    SCH --> PSS
    SQL -.实现.-> RIS
    SQL -.实现.-> PSS
    WIRE --> IDX & AI & SQL
```

严格遵守 [CLAUDE.md](../CLAUDE.md) §5 分层规则与 §7 代码规则：
- `internal/domain/` 零第三方依赖；
- `internal/service/` 不 import 任何 `infra` 包；
- `internal/infra/sqlite/` 所有 DML 语句集中定义在 `queries.go` 包级 `const` 中，所有 DDL 迁移写入 `migrations/011_recall_perf_and_gc.sql`。

---

## 4. 各模块详细设计

### 4.1 SQLite 召回视图重写、轻量覆盖索引与查询计划修复（`P11-001`）

1. **重建 `recall_valid_documents` 视图（`011_recall_perf_and_gc.sql`）**：
   - 将原 `WHERE (d.source_kind='message' AND ...) OR (d.source_kind IN ('summary','summary_chunk') AND ...) OR (d.source_kind='message_chunk' AND ...)` 改写为语义严格等价的：
     ```sql
     WHERE CASE d.source_kind
         WHEN 'message' THEN EXISTS (...)
         WHEN 'summary' THEN EXISTS (...)
         WHEN 'summary_chunk' THEN EXISTS (...)
         WHEN 'message_chunk' THEN EXISTS (...) AND NOT EXISTS (...)
         ELSE 0
     END
     ```
   - 彻底消除 SQLite `MULTI-INDEX OR` 优化器误判，使前台 `sqlRecallVectorWithDimensions` 与 `sqlRecallCoverageWithVectors` 重新命中 `idx_recall_documents_session_time(session_key, event_from, id)`。
2. **新增无 BLOB 轻量覆盖索引（`011_recall_perf_and_gc.sql`）**：
   - `idx_recall_vectors_ready ON recall_vectors(model_key, document_id, content_version, dimensions, (length(vector)))`：唯一表达式覆盖索引，仅存元数据列与 `length(vector)` 整数长度，完全避开数 KB `vector BLOB` 溢出页；
   - `idx_recall_documents_gen2 ON recall_documents(id, source_version, source_kind) WHERE source_kind IN ('message_chunk', 'summary_chunk')`：按 `id` 顺序精确覆盖二代文档，跳过一代旧行并避免 `USE TEMP B-TREE FOR ORDER BY`；
   - `idx_conversation_summary_version ON conversation_summary(id, content_version)`：按主键序覆盖脏摘要检查，避免扫描 `conversation_summary` 正文页。
3. **重构核心召回 SQL（`internal/infra/sqlite/queries.go`）**：
   - `sqlListPendingRecallChunkVectors` 与 `sqlActivateRecallChunks`：先通过 `idx_recall_documents_gen2` 左反连接 `idx_recall_vectors_ready` 物化缺失向量的 `document_id`，再经 `missing m CROSS JOIN recall_valid_documents d ON d.id = m.id` 强制以物化候选集驱动主键点查——**稳态 0 待建时关联子查询执行 0 次**；`expected(dimensions)` 改为以 `recall_vectors v` 驱动 `CROSS JOIN recall_valid_documents d` 按 `v.document_id DESC LIMIT 1` 命中 `idx_recall_vectors_ready` 首行即停；
   - `sqlRecallCoverageWithVectors`：对 `p` 与 `scoped` 显式声明 `AS MATERIALIZED` 并采用 `p CROSS JOIN recall_valid_documents d` 驱动，消除 4 次视图重复展开与 `generation=2` 下的 `messages` 全表扫描（`SCAN m`）；同时 `vector_state` 显式使用 `INDEXED BY idx_recall_vectors_ready` 实现纯覆盖索引零回表；
   - 优化 `sqlListDirtyRecallChunkSources` 的 `summary_chunk` 分支索引扫描开销。

### 4.2 旧代派生索引清理与 SQLite 物理体积缩减（`P11-001`）

1. **迁移期存量清理（`011_recall_perf_and_gc.sql`）**：
   - 仅在 `(SELECT active_generation FROM recall_index_state WHERE id = 1) = 2` 时执行一代派生数据删除（覆盖 `recall_fts` 全表旧条目、`recall_document_messages`、`recall_vectors`、`recall_documents`、`recall_indexed_sources` 中 `source_kind IN ('message', 'summary')` 的记录），并清理孤儿 `recall_document_messages` 及 `content_version <> source_version` 的过期向量；
   - 当库处于 `active_generation = 1`（新建库或正在从一代平滑升级至二代）时自动跳过，100% 保障升级窗口期可用性与既有单测兼容。
2. **运行时幂等瘦身接口 `PruneLegacyRecallIndex(ctx context.Context, keepModelKey string) (bool, error)`**：
   - 检查 `active_generation == 2` 后，在事务内幂等删除：
     1) 残留一代派生数据（`source_kind IN ('message', 'summary')`、`recall_fts` 全部旧条目与孤儿 `recall_document_messages`）；
     2) 孤立或版本过期的 `recall_vectors`；
     3) 当 `keepModelKey != ""` 且当前 `keepModelKey` 下所有有效二代文档均已具备同维数有效向量（无待建向量）时，清理其他已废弃 `model_key` 的历史向量；
   - 事务内清理命中时执行 FTS5 紧缩（`INSERT INTO recall_fts(recall_fts) VALUES('optimize')`、`INSERT INTO recall_chunk_fts(recall_chunk_fts) VALUES('optimize')`）；
   - 事务提交后读取 `PRAGMA freelist_count`，若空闲页 `>= 256`（默认 4KB 页即 `>= 1 MiB` 可回收空间），在**事务外**执行 `VACUUM` 与 `PRAGMA wal_checkpoint(TRUNCATE)`，真正缩减磁盘上的 `plumebot.db` 与 `plumebot.db-wal` 体积；在线并发期若因锁繁忙导致 `VACUUM` 跳过，记录 `Warn` 日志降级放行（释放页已归入 `freelist` 复用，留待后续空闲或启动期 `Open()` 兜底紧缩）。

### 4.3 `RecallIndexer` 脏标记门控、事件唤醒与维数预热（`P11-002`）

1. **修复 `activated` 状态机**：
   - 启动首轮及每次检查通过 `ActiveRecallGeneration(ctx)` 获知当前已是 `2` 时直接置 `activated = true`，彻底消除每 3s 的 `SELECT recall_index_state`；
   - 若启动时即已处于二代，立即执行一次轻量 `PruneLegacyRecallIndex`；若为运行期首次由 `1 -> 2` 切换，等待安全宽限期（如 `1 * time.Minute`，保护切换瞬间已锁定一代的在途查询）后再触发一次 `PruneLegacyRecallIndex`。
2. **`vectorDirty` 内存门控**：
   - 仅在启动首轮、`source.applied > 0`、上轮 `vector.observed > 0` 或上轮 `vector.err != nil` 时执行 `indexVectors`；一旦扫空（`vector.observed == 0 && vector.err == nil`），空闲期 `0` 次执行 `ListPendingRecallChunkVectors`。
3. **非阻塞事件唤醒 `Notify()` 与兜底周期放宽**：
   - 新增容量为 1 的 `wakeCh chan struct{}` 与 `Notify()` 方法，在消息入库/描述回填及摘要归档路径触发非阻塞通知；
   - 将空闲兜底轮询间隔由 `3s` 放宽至 `60s`（保留选项注入支持快速单测），兼顾新消息亚秒级建索引与空闲零噪音。
4. **向量维数预热**：
   - 启动或首轮运行若 `embedder.Dimensions() == 0`，调用 `LatestRecallVectorDimensions(ctx, modelKey)` 预热已知维数并缓存（或通过 `OpenAIEmbedder.SeedDimensions(dim)` 注入），彻底消除重启后 `Dimensions() == 0` 触发双倍扫描的路径。

### 4.4 `PluginScheduler` 首行索引查询与空表休眠（`P11-002`）

1. **`domain.PluginScheduleStore` 新增 `NextPluginScheduleFireAt(ctx context.Context) (int64, bool, error)`**：
   - 对应 SQL 常量 `SELECT fire_at FROM plugin_schedules ORDER BY fire_at ASC LIMIT 1`，直接命中 `idx_plugin_schedules_fire_at` 首行返回，取代原 `nextDelay()` 全表扫描 `ListPluginSchedules`。
2. **空表事件驱动休眠**：
   - 当 `NextPluginScheduleFireAt` 返回 `ok == false`（表空）时，不再每 15s 触发定时器执行 `Tick` + `nextDelay` 双查，而是停止短周期定时器并阻塞等待 `wakeCh`（`Apply` 创建计划时立即 `notifyWake()` 重新计算精确触发时间）；
   - 有待执行计划时按 `fire_at - now` 精确设定下一次唤醒（默认附带 `15m` 挂钟漂移兜底上限与独立 `15s` 错误重试间隔），避免每 15s 无效轮询。

### 4.5 `infra/qqbot` 凭证后台预刷新、`/gateway` 缓存与连接池调优（`P11-003`）

1. **`TokenSource` 后台提前静默续期**：
   - 严格保留现有 `expiresAt = now + ttl - tokenRefreshSkew (60s)` 硬安全边界与 `Token(ctx)` 同步单飞刷新逻辑，确保既有虚拟时钟单测 `TestTokenSourceExpiresInFormatsAndEarlyRenewal` 100% 兼容；
   - 新增由 `Gateway.Run(ctx)` 托管生命周期的后台预刷新协程：当获取到新 Token 且 `ttl > 180s` 时，设定定时器于 `ttl - 120s`（早于 `expiresAt` 60 秒）静默触发单飞刷新，失败按退避重试直至落回同步兜底，使在线发消息与重连获取 Token 恒命中内存（~0 ms）。
2. **`Gateway` `/gateway` URL 缓存与快速 `Resume` 直连**：
   - 在 `Gateway` 实例内缓存最近一次成功获取的 `gwURL` 与时间戳（默认 `gatewayURLCacheTTL = 15 * time.Minute`，支持 `GatewayOptions` 配置与时钟注入）；
   - 收到服务端 `opReconnect (op=7)` 执行快速 `Resume` 或 TTL 内闪断重连时直接复用缓存 `gwURL` 建连，省去串行 `GET /gateway`（~313 ms）；
   - **安全失效护栏**：一旦 `DialContext` 握手报错，或 `serveConn` 未达 `READY`/`RESUMED` 即断开（`!sessionHealthy`，含 `4004`/`4006`/`4009`/`opInvalidSession`），立即清空 `gwURL` 缓存确保下轮重连重新拉取最新接入点。
3. **HTTP 连接池保活调优**：
   - `NewTokenSource` 与 `NewOpenAPIClient` 未传自定义 `HTTPClient` 时，克隆 `http.DefaultTransport` 并配置 `IdleConnTimeout = 5 * time.Minute`、`MaxIdleConnsPerHost = 4`、`ForceAttemptHTTP2 = true`，降低低频请求与重连时的重复 TCP/TLS 握手耗时。

---

## 5. 三批次拆解与执行流程

严格遵循 **单批实现 → 单元测试 → `go build/vet/test -race` 门禁 → 审核确认** 闭环，分 3 个独立批次落地：

| 批次 | 任务编号 | 涉及模块 | 核心交付与验收标准 | 状态 |
|---|---|---|---|:-:|
| **第一批** | `P11-001` | `internal/domain`<br>`internal/infra/sqlite` | **召回 SQL 执行计划重构、无 BLOB 覆盖索引与旧代派生存储瘦身**：<br>① 新增迁移 `011_recall_perf_and_gc.sql`（`CASE` 视图重写、`idx_recall_vectors_ready` / `idx_recall_documents_gen2`、存量 `active_generation=2` 即时清理）；<br>② 重构 `queries.go` 中 `sqlListPendingRecallChunkVectors` / `sqlActivateRecallChunks` / `sqlRecallCoverageWithVectors` / `sqlListDirtyRecallChunkSources`；<br>③ 扩展 `domain.RecallIndexStore` 与 `sqlite.Storage` 实现 `ActiveRecallGeneration`、`LatestRecallVectorDimensions` 与 `PruneLegacyRecallIndex`（FTS5 `optimize` + 事务外 `VACUUM` + `wal_checkpoint(TRUNCATE)`）；<br>④ 新增 `EXPLAIN QUERY PLAN` 守卫单测与磁盘体积缩减单测；全量 `go build/vet/test -race ./...` 全绿。 | ✅ |
| **第二批** | `P11-002` | `internal/domain`<br>`internal/service/memory`<br>`internal/service/event`<br>`internal/infra/sqlite`<br>`internal/infra/ai`<br>`cmd/bot` | **`RecallIndexer` 脏标记门控与事件唤醒 + `PluginScheduler` 空表零轮询**：<br>① 修复 `RecallIndexer` `activated` 状态机，落地 `vectorDirty` 门控、`Notify()` 唤醒、60s 空闲兜底、维数预热与二代切换宽限期后触发 `PruneLegacyRecallIndex`；<br>② `cmd/bot` 将消息入库/回填与摘要保存路径接入 `RecallIndexer.Notify()`；<br>③ 新增 `NextPluginScheduleFireAt`，改造 `PluginScheduler` 空表阻塞等待 `wakeCh`；<br>④ 单测验证稳态空闲 `0` 次全表向量扫描与 `0` 次插件定时轮询，写入后即时唤醒；全量 `go build/vet/test -race ./...` 全绿。 | ✅ |
| **第三批** | `P11-003` | `internal/infra/qqbot`<br>`CLAUDE.md`<br>`docs/roadmap.md`<br>`docs/architecture.md`<br>`docs/perf-optimization-plan.md` | **QQBot 凭证后台预刷新、`/gateway` 接入点缓存、连接池调优与台账收官**：<br>① `TokenSource` 新增生命周期绑定后台预刷新（`ttl - 120s`），保持既有 `ttl - 60s` 边界与虚拟时钟单测全绿；<br>② `Gateway` 缓存 `gwURL`（`15m` TTL，`opReconnect` 直连，握手失败或 `!sessionHealthy` 立即失效）；<br>③ `TokenSource` / `OpenAPIClient` 默认 HTTP `Transport` 连接池保活调优；<br>④ 补齐 `qqbot` 预刷新与网关缓存单测，更新 `CLAUDE.md` 与文档台账并全量 `go build/vet/test -race ./...` 验收收官。 | ⏳ |

---

## 6. 关键风险护栏与决策记录表

| 项 | 风险 / 决策主题 | 护栏与定案结论 |
|---|---|---|
| 1 | 升级期平滑过渡与既有单测兼容 | `011` 迁移与 `PruneLegacyRecallIndex` 均以 `active_generation = 2` 为严格前提；运行期首次由 `1 -> 2` 切换后留出宽限期（默认 1 分钟），保障 `TestRecallChunkUpgradePreservesSourcesAndRestoresCrossMessageEvidence` 等在途一代查询与旧代单测 100% 通过。 |
| 2 | SQLite `VACUUM` 事务限制与锁阻塞 | SQLite 严禁在事务内执行 `VACUUM`；必须在清理事务提交后检查 `PRAGMA freelist_count >= 256` 再于事务外单独执行 `VACUUM` 与 `PRAGMA wal_checkpoint(TRUNCATE)`，避免高频空转或语法报错。 |
| 3 | 原始业务数据零损边界 | 瘦身清理严格限定于召回派生表（`recall_documents` / `recall_fts` / `recall_document_messages` / `recall_vectors` / `recall_indexed_sources`），绝不触碰 `messages`、`conversation_summary` 及任何业务配置/画像表。 |
| 4 | `TokenSource` 虚拟时钟单测兼容 | 后台预刷新仅作用于真实定时器驱动的在线运行期（`ttl - 120s`），不改变 `Token(ctx)` 在 `now >= expiresAt (ttl - 60s)` 时同步刷新的契约，确保既有单测零改动通过。 |
| 5 | `/gateway` 接入点漂移兜底 | `gwURL` 缓存带 15 分钟 TTL，且任何 `DialContext` 失败或未收到 `READY`/`RESUMED` 即断开的场景立即清空缓存，杜绝连接失效旧节点导致死循环。 |
| 6 | 分层与 SQL 规范约束 | 所有新增 SQL DML 必须以常量沉淀至 `internal/infra/sqlite/queries.go`；`service` 层不直接 import `infra`；零新增外部依赖与配置项。 |
