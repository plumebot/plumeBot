# PlumeBot P6-003 稳定性收官与无界资源治理计划书

> 状态：**已完结（P6-003-1～P6-003-3 全部落地）**
> 日期：2026-11-28
> 关联文档：[architecture.md](architecture.md)、[roadmap.md](roadmap.md)、[CLAUDE.md](../CLAUDE.md)
> 本文档只做**架构、资源治理边界、数据结构、生命周期与测试验证设计**，不含业务代码实现。

---

## 1. 背景与设计目标

在第一～五阶段与第七～十阶段（`P10-001`～`P10-003`）全部完结后，[roadmap.md](roadmap.md) 中唯一尚未闭环的阶段任务为第六阶段的 **`P6-003`（稳定性验证）**，及其关联的遗留事项 **`B-004`**（无界 map 内存治理）、**`B-036`**（`group_config` 内存缓存与失效评估）以及 **`B-022`**（`data/image_cache/` 磁盘只增不清与并发落盘竞态）。

针对连续运行数小时乃至长期守护场景，全仓盘点出四类资源隐患：

1. **会话/请求级内存映射只增不删（`B-004`）**：`service/event` 限流器、`service/memory` 上下文窗口/群画像缓存/摘要热链/压缩失败冷却表、`service/control` 会话互斥锁、`handler/web` 每 IP 限流表随历史触达会话与来源 IP 数单调累积；`infra/ai.EinoMediaDescriber` 缓存达到硬编码软上限 `2000` 后永久停写新图片描述。
2. **磁盘图片缓存只增不清且存在写竞态（`B-022`）**：[imagecache.go](file:///D:/vscode/VsCodeWork/plumebot/internal/infra/imagecache/imagecache.go#L27-L43) 的 `Save` 采用 `os.Stat` + `os.WriteFile`，并发写入同一内容 MD5 时存在 TOCTOU 与读到半写空文件的风险，且 `<dir>/image_cache/` 缺乏按文件年龄与总容量/总数量清理机制。
3. **热路径群配置点查与缓存一致性收口（`B-036`）**：[control.go](file:///D:/vscode/VsCodeWork/plumebot/internal/service/control/control.go#L169-L191) 对每条非 `@` 群消息触发 `GetGroupConfig` 单 PK 查询；需在不破坏「群首次触达自动建行」及「管理面写/删即时生效」语义的前提下，纳入有界短 TTL 缓存并打通管理面缓存失效链路。
4. **异步压缩协程退出排空与全链路长稳压测缺位（`P6-003`）**：[compress.go](file:///D:/vscode/VsCodeWork/plumebot/internal/service/memory/compress.go#L47-L63) 后台 `go c.run(...)` 缺少停机排空等待（重启或关闭瞬间可能与 `storageInfra.Close()` 产生竞态），且缺少针对堆内存、goroutine 泄漏、SQLite 文件/缓存体积增长与 API 调用频控的自动化回归与长稳测试套件。

**本阶段核心目标**：

- 解除 [CLAUDE.md](../CLAUDE.md) 中 `P6-003` 的跨阶段禁令，按 **3 个子阶段**稳步收官 `B-004`、`B-022`、`B-036` 与 `P6-003`；
- **零新增第三方依赖**（纯 Go 标准库实现泛型 LRU + TTL 缓存与原子磁盘清理）；
- **零 `config.yaml` 配置噪音**（各组件内部定义合理默认阈值与可控构造选项，不污染用户配置模板）；
- **100% 保持既有业务语义**：管理面配置修改/删除即时生效、闲置摘要淘汰不丢失热链与序号、并发窗口写入与淘汰不丢消息。

---

## 2. 范围边界

### 包含

- **通用纯标准库有界缓存底座**：新增 `pkg/ttlcache`（基于 `container/list` + `sync.Mutex` 实现泛型 LRU + 固定 `TTL`/滑动 `IdleTTL` + `OnEvict` 回调 + 可注入虚拟时钟）。
- **边缘层与 AI 描述缓存治理（`B-004`、`B-022`）**：
  - `internal/infra/imagecache`：`O_WRONLY|O_CREATE|O_EXCL` 原子去重落盘、命中刷新 `mtime`、`Prune()` 双阈值（年龄 + 总字节/总文件数）清理与启动/写入节流触发；
  - `internal/service/event.rateLimiter`、`internal/handler/web.ipLimiter` 接入有界 `IdleTTL` 淘汰；
  - `internal/infra/ai.EinoMediaDescriber` 成功描述缓存升级为 `2000` 容量真 LRU，失败冷却表 `fails` 定期清扫过期项并限制容量。
- **核心记忆链与控制面内存治理（`B-004`、`B-036`）**：
  - `internal/service/memory`：`Window` 墓碑位并发安全淘汰、`ProfileCache` 有界淘汰、`SummaryStore` 淘汰前安全归档防丢摘要、`Compressor` 冷却表清理与 `sync.WaitGroup` / `Wait()` / `MemoryService.Close()` 停机排空；
  - `internal/service/control`：引用计数会话互斥锁（空闲 `refs == 0` 即删）+ `group_config` 短 TTL 有界缓存；
  - `internal/domain/admin.go` 新增 `GroupConfigInvalidator` 消费侧接口，`internal/service/admin` 写/删群配置后即时触发失效。
- **生命周期接线、双层稳定性压测与台账收官（`P6-003`）**：
  - `cmd/bot/main.go` 启动期执行 `imgCache.Prune()`、优雅停机链路在 `storageInfra.Close()` 之前执行 `memorySvc.Close()`；
  - `cmd/bot/stability_test.go` 建立「默认 `-race` 快速确定性压测 + `PLUMEBOT_SOAK_DURATION` 长稳浸泡压测」双层验证；
  - 解除 `CLAUDE.md` `P6-003` 禁令，更新 `docs/roadmap.md` 与 `docs/architecture.md`。

### 明确不包含

- 不引入外部缓存或监控依赖（如 `hashicorp/golang-lru`、`prometheus` 等）。
- 不向 `config.yaml` / `pkg/config/config.default.yaml` 添加低层内存淘汰参数或磁盘 GC 参数（避免配置膨胀，阈值由代码常量与构造函数 `Option` 控制）。
- 不修改现有业务协议或改变功能语义（如 `group_config` 自动建行、`DeleteGroupConfig` 非持久语义、摘要热链容量 `SummaryCap = 5`、窗口容量 `WindowCap = 100` 等均保持不变）。

---

## 3. 总体治理架构与 DDD 分层边界

```mermaid
flowchart TB
    subgraph PKG["pkg/ 通用纯标准库工具"]
        LRU["pkg/ttlcache (泛型 LRU + IdleTTL/TTL + 可注入 Clock)"]
    end

    subgraph MEM["内存有界治理 (B-004 + B-036)"]
        RL["service/event: rateLimiter (IdleTTL 1h, Cap 4096)"]
        WIN["service/memory: Window (IdleTTL 24h, Cap 1000 + evicted 墓碑锁)"]
        PROF["service/memory: ProfileCache (IdleTTL 6h, Cap 1024 + Invalidate)"]
        SUM["service/memory: SummaryStore & Compressor (淘汰前幂等归档 + 冷却清理 + WaitGroup 排空)"]
        CTL["service/control: 引用计数会话锁(空闲=0) + GroupConfig 缓存(TTL 30s, Cap 1024 + Invalidate)"]
        DESC["infra/ai: EinoMediaDescriber (2000 真 LRU + 过期冷却清理)"]
        WEB["handler/web: ipLimiter (IdleTTL 1h, Cap 4096)"]
    end

    subgraph DISK["磁盘图片缓存治理 (B-022)"]
        IMG["infra/imagecache: O_CREATE|O_EXCL 原子去重 + 命中刷新 mtime + MaxAge(7d)/MaxBytes(256MiB)/MaxFiles(4096)"]
    end

    LRU --> RL & PROF & CTL & DESC & WEB
```

严格遵守 [CLAUDE.md](../CLAUDE.md) §5 分层规则与 §7 代码规则：

- **`pkg/ttlcache`**：纯 Go 标准库实现（仅用 `container/list`、`sync`、`time`），供 `service/*`、`infra/*`、`handler/*` 复用，不依赖任何业务包。
- **`internal/domain/`**：保持零第三方库依赖；仅在 [admin.go](file:///D:/vscode/VsCodeWork/plumebot/internal/domain/admin.go) 新增消费侧接口 `GroupConfigInvalidator`，与既有 `GroupProfileInvalidator` 对称。
- **`internal/service/`**：不 import 任何 `infra` 包；`service/admin` 仅通过可选/消费侧 `domain.GroupConfigInvalidator` 通知 `service/control` 失效缓存，不直接耦合实现细节。
- **`cmd/bot/main.go`**：负责将 `controlSvc` 注入 `admin.NewService(...)` 并串接启动期 `imgCache.Prune()` 与停机期 `memorySvc.Close()` 排空顺序。

---

## 4. 各模块治理详细设计

### 4.1 `pkg/ttlcache` 通用泛型有界缓存

基于 Go 标准库 `container/list` + `map[K]*list.Element` + `sync.Mutex` 实现并发安全泛型缓存 `Cache[K comparable, V any]`：

- **支持能力**：
  - `MaxEntries int`（`<= 0` 表示不按容量驱逐，仅按过期清理；`> 0` 超限按 LRU 淘汰最久未访问项）；
  - `TTL time.Duration`（固定生存期：写入/覆盖时起算）与 `IdleTTL time.Duration`（滑动空闲期：每次 `Get` / `GetOrLoad` / `Set` 刷新活跃时间）；
  - `Now func() time.Time`（默认 `time.Now`，便于单测与确定性压测注入虚拟时钟）；
  - `OnEvict func(key K, val V, reason EvictReason)`（区分 `EvictExpired`、`EvictCapacity`、`EvictDelete`，注意锁边界避免回调重入死锁）。
- **摊还清理策略**：每次写操作（或按操作计数触发）从链表尾（最旧访问端）顺次清理过期条目，单次清扫有步数预算上限（避免极端大表阻塞长尾延迟），并提供显式 `PurgeExpired() int` 供测试与周期维护调用。

### 4.2 `service/event` 限流器与 `handler/web` IP 限流器（`B-004`）

- **`service/event.rateLimiter`**（[ratelimit.go](file:///D:/vscode/VsCodeWork/plumebot/internal/service/event/ratelimit.go)）：
  - 将 `limit map[string]*rate.Limiter` 替换为 `ttlcache.Cache[string, *rate.Limiter]`，默认 `IdleTTL = 1 * time.Hour`、`MaxEntries = 4096`。
  - **等价性证明**：令牌桶默认补充速率 `2/s`、突发容量 `20`，仅 `10s` 即可回满全部令牌；闲置 `1h` 的桶早已处于满桶状态，淘汰后下次请求重建新桶同样是满桶状态，限流语义零偏差。
- **`handler/web.ipLimiter`**（[middleware.go](file:///D:/vscode/VsCodeWork/plumebot/internal/handler/web/middleware.go)）：
  - 将 `limiters map[string]*rate.Limiter` 替换为 `ttlcache.Cache[string, *rate.Limiter]`，默认 `IdleTTL = 1 * time.Hour`、`MaxEntries = 4096`。
  - 防止管理端端口遭遇多源 IP 扫描或代理头轮换时产生无界内存累积。

### 4.3 `service/memory` 上下文窗口与群画像缓存（`B-004`）

1. **上下文窗口 `Window`**（[window.go](file:///D:/vscode/VsCodeWork/plumebot/internal/service/memory/window.go)）：
   - 保持 `sessions sync.Map` 高并发无全局锁设计，为 `sessionWindow` 增加 `lastActive time.Time` 与 **`evicted bool` 墓碑标记**；
   - 默认预算：`IdleTTL = 24 * time.Hour`、`MaxSessions = 1000`（支持构造函数/选项注入测试值与可控时钟）；
   - **并发安全淘汰协议（杜绝写入落入孤立切片丢消息）**：
     - 清理时先遍历并筛选超出 `IdleTTL` 或超出 `MaxSessions` 最久未活跃会话；
     - 对候选条目加 `sw.mu.Lock()` 二次确认仍未近期活跃 → 置 `sw.evicted = true`、清空 `sw.data = nil` → 在持锁或确定墓碑后调用 `w.sessions.CompareAndDelete(key, sw)` → 解锁；
     - `AppendToSession` / `GetWindow` / `BackfillParts` / `RemoveByIDs` 在 `sw.mu.Lock()` 后检查 `sw.evicted`：若为 `true` 则立即释放锁并在 `AppendToSession` 中循环重试 `LoadOrStore` 获取新实例（只读操作视作空窗/忽略）；
     - 活跃群全量历史均已同步落盘 SQLite `messages` 表，长期闲置窗口淘汰后仅释放内存，不影响长期记忆检索。
2. **群画像缓存 `ProfileCache`**（[profile.go](file:///D:/vscode/VsCodeWork/plumebot/internal/service/memory/profile.go)）：
   - 将 `groups map[string]*entity.GroupProfile` 替换为 `ttlcache.Cache[string, *entity.GroupProfile]`，默认 `IdleTTL = 6 * time.Hour`、`MaxEntries = 1024`；
   - 保留 `nil` 指针负缓存语义（`ErrNotFound` 查过即缓存 `nil` 避免重复查库）与 `Invalidate(groupID)` 接口（`P7-001` 管理面写/删群画像后立即生效）。

### 4.4 `service/memory` 摘要热链与异步压缩器（`B-004` + 协程排空）

1. **摘要热链 `SummaryStore`**（[summary.go](file:///D:/vscode/VsCodeWork/plumebot/internal/service/memory/summary.go)）：
   - 默认预算：`IdleTTL = 24 * time.Hour`、`MaxSessions = 1000`；跟踪每个 `chatID` 的最近访问时刻与压缩保护状态；
   - **安全归档淘汰协议（杜绝丢摘要与 `seq` 回退）**：
     - 正常 `Append` 路径仍**不立即落库**（100% 保持既有单测 [summary_test.go](file:///D:/vscode/VsCodeWork/plumebot/internal/service/memory/summary_test.go) 与“热链未满不写 DB”约定）；
     - 仅当某个闲置会话即将被从内存淘汰（超出 `IdleTTL` 或 `MaxSessions` LRU 驱逐）时，**先**将该会话热链内全部摘要依次调用 `s.store.SaveSummary(ctx, sum)` 幂等落库（`(chat_id, seq)` UPSERT 语义天然幂等）；
     - 若任一条归档写入失败，记录 Warn 并**中止本次淘汰（保留在内存中）**；正在压缩中的 `chatID` 跳过淘汰；
     - 归档全部成功后从内存移除 `chains[chatID]` 与 `nextSeq[chatID]`；当该会话未来再次活跃时，`ensureLoaded` 自动从 SQLite 回灌最新摘要并恢复 `nextSeq = maxSeq + 1`。
2. **压缩编排器 `Compressor` 与停机排空**（[compress.go](file:///D:/vscode/VsCodeWork/plumebot/internal/service/memory/compress.go)、[memory.go](file:///D:/vscode/VsCodeWork/plumebot/internal/service/memory/memory.go)）：
   - 在 `compress` 成功后主动 `delete(c.lastAttempt, chatID)`，并在 `Trigger` 时清扫已超出 `CompressCooldown`（`60s`）的过期冷却记录；
   - 增加 `wg sync.WaitGroup`（`Trigger` 启动 `go c.run(...)` 前 `wg.Add(1)`，结束 `defer wg.Done()`），并提供 `Compressor.Wait()` 与 `MemoryService.Close() error`（排空在途压缩协程并将热链刷盘或等待完成，供主程序优雅退出阶段在 `storageInfra.Close()` 之前调用）。

### 4.5 `service/control` 会话锁与群配置缓存（`B-004` + `B-036`）

1. **引用计数会话互斥锁（`B-004`）**：
   - 将 `locks sync.Map` 替换为受 `lockMu sync.Mutex` 保护的 `map[string]*refLock`（含 `mu sync.Mutex` 与 `refs int`）；
   - `lock(key)` 在 `lockMu` 下获取或创建 `*refLock` 并 `refs++`，解锁 `lockMu` 后再 `rl.mu.Lock()`；`unlock(key, rl)` 先 `rl.mu.Unlock()`，再在 `lockMu` 下 `refs--`，当 `refs == 0` 且指针仍为当前实例时立即 `delete(s.locks, key)`；
   - 效果：无任何并发操作时 `len(s.locks) == 0`，彻底消除控制面锁表内存泄漏。
2. **群配置短 TTL 有界缓存与即时失效（`B-036`）**：
   - 在 `ControlService` 中引入 `ttlcache.Cache[string, entity.GroupConfig]`，默认固定 **`TTL = 30 * time.Second`、`MaxEntries = 1024`**（使用固定 `TTL` 而非 `IdleTTL`，确保即使在高频活跃群下也存在 `<= 30s` 兜底刷新上限）；
   - 行为约束：
     - 命中缓存直接返回，消除热路径每条非 `@` 群消息对 SQLite 的点查；
     - `GetGroupConfig` 返回 `ErrNotFound` 时执行自动建行 `UpsertGroupConfig(defaultGC)`：**仅当建行落库成功时才将 `defaultGC` 写入缓存**，若写库失败仅告警不写缓存（保证下条消息可重试建行）；
   - **管理面即时失效**：
     - 在 `internal/domain/admin.go` 定义消费侧接口：
       ```go
       type GroupConfigInvalidator interface {
           InvalidateGroupConfig(groupID string)
       }
       ```
     - `ControlService` 实现 `InvalidateGroupConfig(groupID string)`（删除缓存对应项）；
     - `admin.Service` 通过新增 `admin.WithGroupConfigInvalidator(inv domain.GroupConfigInvalidator)` 注入，在 `UpsertGroupConfig` 与 `DeleteGroupConfig` 写库成功后调用，实现管理端改/删配置 **0ms 即时生效**，同时确保 `DeleteGroupConfig` 后的下条群消息仍触发 `ErrNotFound` 自动建行。

### 4.6 `infra/ai.EinoMediaDescriber` 缓存治理（`B-004`）

- 将 [mediadescriber.go](file:///D:/vscode/VsCodeWork/plumebot/internal/infra/ai/mediadescriber.go) 中 `cache map[string]string` 替换为容量 `maxDescCacheEntries = 2000` 的 `ttlcache.Cache[string, string]`（`IdleTTL = 0`，纯容量真 LRU 淘汰）：
  - 消除原先「满 `2000` 后永久拒绝缓存新图片」导致的长期运行命中率跌零问题；热点图片被命中自动移至链表头，冷门老图自动淘汰。
- 对 `fails map[string]time.Time` 增加读写时过期条目清扫（清理 `now >= retryAt` 的失效冷却记录），若当前仍达上限 `2000` 再拒绝新增，防止冷却表长期残留过期键。

### 4.7 `infra/imagecache` 原子去重与磁盘清理（`B-022`）

针对 [imagecache.go](file:///D:/vscode/VsCodeWork/plumebot/internal/infra/imagecache/imagecache.go) 进行安全与容量双加固：

1. **并发安全原子去重落盘（消除 TOCTOU 与半写风险）**：
   - `Cache` 内部持 `mu sync.Mutex`（跨 goroutine 串行化同目录写入与清理判断），写入流程：
     1. 尝试 `os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)`；
     2. 若返回 `os.ErrExist`：说明同 MD5 文件已完整落盘，调用 `os.Chtimes(path, now, now)` 刷新访问修改时间（实现磁盘真 LRU），直接返回 `filepath.Abs(path)`；
     3. 若新建成功：写入全部字节并 `Close()`；若 `Write` 或 `Close` 任一步失败，立即 `os.Remove(path)` 清理残损文件并返回 error；
     4. 仅在完整写入并关闭成功后，更新节流计数器并按需触发清理。
2. **双阈值磁盘清理 `Prune()`**：
   - 默认常量（可通过 `Option` 注入测试阈值与虚拟时钟）：
     - `DefaultMaxAge = 7 * 24 * time.Hour`（7 天未命中自动清理）；
     - `DefaultMaxBytes = 256 << 20`（256 MiB 容量上限）；
     - `DefaultMaxFiles = 4096`（文件数量上限）；
     - 节流触发参数：`PruneInterval = 10 * time.Minute` 或每累计 `64` 次新文件写入触发一次。
   - 清理规则与安全边界：
     - 仅扫描 `<dir>/image_cache/` 直接子项，跳过目录、跳过符号链接（`entry.Type()&os.ModeSymlink != 0`）与非合法 32 位小写 hex 文件名（保护人工或异常文件）；
     - 第一步：删除 `now.Sub(modTime) > MaxAge` 的过期文件；
     - 第二步：若剩余文件总字节数 `> MaxBytes` 或文件数 `> MaxFiles`，按 `(ModTime ASC, Name ASC)` 排序依次删除最旧文件直至同时满足 `totalBytes <= MaxBytes && totalFiles <= MaxFiles`；
     - 若缓存目录尚不存在，视作空目录直接返回零清理，不报错。
   - **上游容错验证**：被清理的老图对应的消息若已完成描述回填，Prompt 仍直接使用 `Part.Description`；未描述的老图在 `loadImageBytes` 读本地文件失败后返回 `[图片]` 占位，不断链。

---

## 5. 端到端并发与长稳验证方案（`P6-003`）

在 `cmd/bot/stability_test.go`（并辅以各包单元测试）构建双层验证体系：

### 第一层：日常确定性高并发回归压测（纳入 `go test -race ./...`，耗时 < 5s）

- **真实组装环境**：`t.TempDir()` 下开启真实 SQLite（含全量迁移）、`imagecache.Cache`（缩小阈值以触发真淘汰）、`MemoryService`（缩小 `IdleTTL` / `MaxSessions` 并注入可控时钟）、`ControlService`（注入可控时钟与 `GroupConfigInvalidator`）、`EventService`、`PluginScheduler`、以及本地无外网 Mock `Agent` / `Summarizer` / `MediaDescriber` / `Sender`（带原子计数器统计实际调用次数）。
- **多波次混合负载**：
  - 并发 20+ 协程模拟 200+ 个动态变化的群聊与私聊会话轮番发送：普通消息、`@bot` 消息、`/cmd` 命令消息、敏感词消息、超出突发容量的限流消息、含 `base64://` 图片的消息；
  - 对活跃群持续投喂超过 `100` 轮消息多次触发一级压缩与二级融合；
  - 模拟管理面并发读写/删除 `group_config` 与 `group_profile` 触发缓存失效。
- **四大硬指标断言**：
  1. **内存与容器条目有界收敛**：各组件缓存条目数始终 `<= MaxEntries`；推进可控时钟越过 `IdleTTL` 并触发清扫后，窗口/画像/限流/摘要热链/控制锁全数回落；再次访问已淘汰摘要会话验证 SQLite 归档完整回灌且 `seq` 单调递增不回退；多波次循环 + `runtime.GC()` 后堆对象无持续线性泄漏；
  2. **磁盘缓存安全受控**：`image_cache` 文件数 `<= MaxFiles`、总体积 `<= MaxBytes`，多次并发写同一图片仅落盘 1 份且无 0 字节损坏残余，超龄老图被精确淘汰；
  3. **Goroutine 零泄漏**：记录启动基线 `runtime.NumGoroutine()`，经历高并发与异步压缩后依次执行 `scheduler.Close()` → `memorySvc.Close()` → `storage.Close()`，等待并断言协程数回落至基线容差范围内；
  4. **API 调用频控与预算守恒**：断言限流丢弃生效、`auto` 模式状态规则严格约束 `Agent` 调用次数、同会话并发满窗不重复触发 `Summarizer`、同内容图片命中描述缓存及失败冷却期内不重复调用视觉模型。

### 第二层：长稳浸泡压测（`PLUMEBOT_SOAK_DURATION` 环境变量门控）

- 新增 `TestStabilitySoak`：未设置 `PLUMEBOT_SOAK_DURATION` 时自动 `t.Skip("set PLUMEBOT_SOAK_DURATION (e.g. 2h) to run soak test")`；
- 显式执行（例如 `PLUMEBOT_SOAK_DURATION=2h go test -v -run TestStabilitySoak ./cmd/bot`）时，按真实时间持续注入混合并发负载，周期采样记录 `HeapInuse`、`HeapObjects`、`NumGoroutine`、`plumebot.db + WAL` 大小、`image_cache` 大小及单位时间模型调用频率，断言无单调泄漏趋势后安全收尾退出。

---

## 6. 三子阶段拆解与执行流程

严格遵循 **分析 → 开发 → 测试 → 提交 commit → review** 闭环流程，分 3 个边界清晰的子阶段依次落地：

| 子阶段 | 任务编号 | 涉及模块 | 核心交付与验收标准 |
|---|---|---|---|
| **子阶段 1** | `P6-003-1` ✅ | `pkg/ttlcache`<br>`internal/infra/imagecache`<br>`internal/service/event`<br>`internal/handler/web`<br>`internal/infra/ai` | **有界缓存底座、边缘限流/描述缓存与图片磁盘缓存治理（`B-022`）**：<br>① 新增 `pkg/ttlcache` 泛型有界缓存与全套单测（LRU、`TTL`/`IdleTTL`、并发安全、`OnEvict`、虚拟时钟）；<br>② 改造 `infra/imagecache` 原子去重落盘、`mtime` 刷新与 `Prune()` 清理 + 并发/淘汰单测；<br>③ 改造 `service/event.rateLimiter`、`handler/web.ipLimiter`、`infra/ai.EinoMediaDescriber`（真 LRU + 过期冷却清理）与对应淘汰单测；<br>④ 门禁：`go build ./... && go vet ./... && go test -race ./...` 全绿。 |
| **子阶段 2** | `P6-003-2` ✅ | `internal/domain`<br>`internal/service/memory`<br>`internal/service/control`<br>`internal/service/admin`<br>`cmd/bot` | **核心记忆链与控制面内存治理（`B-004` + `B-036`）**：<br>① `service/memory` 落地 `Window` 墓碑并发淘汰、`ProfileCache` 有界淘汰、`SummaryStore` 淘汰前安全归档与 `Compressor` 冷却清理 + `WaitGroup` 排空；<br>② `service/control` 落地引用计数会话锁 + `group_config` 短 TTL 有界缓存；<br>③ `domain.GroupConfigInvalidator` + `service/admin` 写/删群配置即时失效接线 + `cmd/bot` 依赖注入；<br>④ 门禁：并发写入与窗口淘汰、摘要淘汰重加载、管理面改/删群配置即时生效单测及全量 `go test -race ./...` 全绿。 |
| **子阶段 3** | `P6-003-3` ✅ | `cmd/bot`<br>`internal/service/event`<br>`CLAUDE.md`<br>`docs/roadmap.md`<br>`docs/architecture.md` | **端到端稳定性压测、生命周期收口与台账全绿收官（`P6-003`）**：<br>① `cmd/bot/main.go` 接入启动期 `imgCache.Prune()` 与停机期 `memorySvc.Close()`；<br>② 新增 `cmd/bot/stability_test.go`（默认快速高并发确定性压测 + `PLUMEBOT_SOAK_DURATION` 浸泡压测）；<br>③ 解除 `CLAUDE.md` `P6-003` 禁令，更新 `docs/roadmap.md`（标 `P6-003` 与第六阶段 `✅`，核销删除 `B-004`/`B-022`/`B-036` 行）及 `docs/architecture.md` 对应章节；<br>④ 门禁：全量 `go build ./... && go vet ./... && go test -race ./...`、短时 soak 实跑及文档一致校验全绿。 |

---

## 7. 关键风险护栏与决策记录表

| 项 | 风险 / 决策主题 | 护栏与定案结论 |
|---|---|---|
| 1 | `Window` 淘汰与并发追加竞态 | `sessionWindow` 采用 **`evicted bool` 墓碑位 + `sw.mu` 锁内二次校验 + `CompareAndDelete`**，写路径遇墓碑自动重试 `LoadOrStore`，杜绝消息写入已被删除的孤立切片。 |
| 2 | `SummaryStore` 淘汰丢失长程摘要 | 保留正常 `Append` 不落库的语义；**仅在淘汰闲置会话前先幂等执行 `SaveSummary` 全量归档**，任一失败则中止淘汰，正在压缩会话跳过淘汰，重启或再次唤醒从归档完整恢复热链与 `nextSeq`。 |
| 3 | `group_config` 缓存与管理面一致性（`B-036`） | 采用短固定 `TTL = 30s` + `domain.GroupConfigInvalidator` 写/删即时失效；`ErrNotFound` 自动建行仅在落库成功时写缓存，确保与 `admin-web-api-plan` §7.2 自动建行及非持久删行语义 100% 一致。 |
| 4 | `imagecache` 写读并发与误删风险（`B-022`） | `O_CREATE\|O_EXCL` 原子创建 + 写/关失败即删残文件；命中刷新 `mtime` 实现真 LRU；`Prune()` 仅操作目录内合法 32 位 hex 普通文件，绝不跟随软链或越界删除。 |
| 5 | 停机期异步压缩与 SQLite 关闭顺序 | `Compressor` 引入 `sync.WaitGroup`，`main.go` 停机链路确保在 `storageInfra.Close()` 之前排空 `memorySvc.Close()`，消除后台压缩协程写已关闭 DB 报错。 |
| 6 | 阈值配置边界 | 全部默认容量与 TTL 常量内聚于各包并支持选项注入测试，**不增加 `config.yaml` 字段**，避免配置迁移负担与多处同步漂移。 |
