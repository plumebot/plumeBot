# PlumeBot 自动更新与多平台发布计划书

> 状态：**已实现（P8-001～P8-004 全部落地）**
> 日期：2026-11-26
> 关联文档：[architecture.md](architecture.md)、[roadmap.md](roadmap.md)、[admin-web-api-plan.md](admin-web-api-plan.md)、[CLAUDE.md](../CLAUDE.md) 分层规则
> 本文档只做**架构、流程与接口设计**，不含业务代码实现。

---

## 1. 背景与目标

PlumeBot 当前已是纯 Go、零 CGO（`CGO_ENABLED=0` + `modernc.org/sqlite`）的跨平台交付项目，默认配置模板（`pkg/config/config.default.yaml`）通过 `//go:embed` 嵌入二进制，管理前端位于根目录 `web/`（Vue 3 + Vite 构建产物，运行时由磁盘目录动态加载，并随 Release 压缩包分发与同步自更新）。为降低多平台部署与版本升级的运维成本，本期规划端到端的自动更新闭环：

1. **CI/CD 多平台发布**：GitHub Actions 在 **`main` 分支**对应的 `v*` Tag 上自动交叉编译 `linux/windows × amd64/arm64` 共 4 个平台的压缩包产物并发布至 GitHub Releases；
2. **兜底加速与安全校验**：支持直连、可选代理与镜像加速前缀两阶段兜底拉取版本元数据与产物压缩包，强制校验 SHA256，且**仅允许升级到严格更新的版本（禁止降级）**；
3. **跨平台替换与优雅重启**：安全替换当前正在运行的可执行文件，按依赖顺序优雅释放 Web 端口、插件子进程、索引器、SQLite 与日志后再自动重启（兼容 Linux 直接运行/nohup/systemd 与 Windows 双击/命令行启动）；
4. **配置按需补全**：仅在更新后的首次启动扫描 `config.yaml`，校验语法与结构，**仅当缺失更新后必要字段时通过 `yaml.v3` AST 无损补全**，不对其他字段、用户自定义值或注释做任何更改，其余缺省项继续走各消费包默认值兜底；
5. **前端设置与更新交互**：管理后端提供系统版本、可升级列表、异步更新触发与进度查询 API，前端「系统更新」页面可查看版本号、选择新版本、观察更新进度并在服务重启后自动重连刷新。

---

## 2. 范围边界

### 本期包含

- **CI/CD 发布流水线**：`.github/workflows/release.yml`（`main` 分支强门控、`go vet` + `go test` 门禁、4 平台压缩包、`checksums.txt`、`manifest.json`）；
- **版本元数据与 CLI 干跑**：`pkg/version`（`ldflags` 注入 + 纯标准库 SemVer 解析比较）及 `cmd/bot` 的 `--version` / `--check-config` 命令行支持；
- **配置扩展与按需补全**：`pkg/config` 新增 `update` 配置段（遵守 B-006 双处同步）、`data/.update_pending` 更新标记门控、`yaml.v3` AST 无损补全与 `config.Validate` 硬必填校验；
- **自更新核心链路**：`internal/domain` 更新接口与纯实体、`internal/infra/updater` 下载/校验/解压/预检/跨平台替换重启实现、`internal/service/update` 缓存/过滤/状态机/互斥锁、`cmd/bot/main.go` 重启通道与起始端口短重试；
- **管理后端与前端页**：`internal/handler/web/handler_system.go`（`/api/v1/system/*`）+ `dto` + `web/src/components/tabs/SystemTab.vue`「系统更新」栏目。

### 本期不包含（明确排除）

- **版本降级 / 回退**：不支持回退到低于当前版本的历史 Release（避免数据库高版本迁移后的 schema 反向不兼容）；
- **本地开发版覆盖更新**：`Version == "dev"` 时禁止原地覆盖可执行文件，防止误覆本地调试产物；
- **插件独立在线更新**：`./plugins` 目录下的第三方子进程插件仍沿用独立构建与部署机制，不纳入本次主程序自更新；
- **`config.yaml` 运行时热更新**：配置变更仍以启动加载为准，在线更新仅在更新后首次启动时对缺失必要键按需落盘；
- **Docker 容器内原地自更新**：容器环境应通过拉取新镜像重建容器升级；可通过 `update.enabled: false` 关闭，后续按需补充容器环境探测拦截提示。

---

## 3. CI/CD 构建与 GitHub Release 规范

### 3.1 触发方式与 `main` 分支强门控

工作流文件：`.github/workflows/release.yml`。

- **触发条件**：仅监听 Tag 推送：
  ```yaml
  on:
    push:
      tags:
        - 'v*'
  ```
- **为什么不能用 `branches: [main]` 或 `if: github.ref == 'refs/heads/main'`（关键避坑）**：
  - 在 `on.push` 中同时写 `branches: [main]` 与 `tags: ['v*']` 是逻辑「或」关系，会导致每次合入 `main` 分支都错误触发 Release 流程；
  - 在 Tag 推送事件中，`github.ref` 的值是 `refs/tags/vX.Y.Z` 而不是 `refs/heads/main`，若写 `if: github.ref == 'refs/heads/main'` 会导致所有 Tag 都被跳过。
- **正确门控实现**：
  - `actions/checkout` 必须设置 `fetch-depth: 0`（获取完整提交历史）；
  - 紧接执行 SemVer 格式校验、`VERSION` 文件一致性校验与分支祖先校验步骤：
    - 校验根目录 `VERSION` 文件存在且去除空白后与 `${TAG}` 完全一致，防止漏改 `VERSION` 直接打 Tag 发布；
    ```bash
    git fetch origin main:refs/remotes/origin/main
    git merge-base --is-ancestor "${GITHUB_SHA}" refs/remotes/origin/main
    ```
  - 只有当该 `v*` Tag 符合 SemVer、与 `VERSION` 一致且指向的 commit 确实位于 `origin/main` 分支历史中时，才继续执行测试、编译与 Release 发布；任一门控不通过时流水线立即失败中止，绝不构建或发布产物。

### 3.2 测试门禁与编译参数

- **测试门禁**：构建产物前在 `ubuntu-latest` runner 执行：
  ```bash
  go vet ./...
  go test ./...
  ```
- **统一编译标志**（`CGO_ENABLED=0`，纯 Go 单 runner 完成全部 4 平台交叉编译）：
  ```bash
  CGO_ENABLED=0 GOOS=${GOOS} GOARCH=${GOARCH} go build -trimpath \
    -ldflags "-s -w -X plumebot/pkg/version.Version=${TAG} -X plumebot/pkg/version.Commit=${GITHUB_SHA} -X plumebot/pkg/version.BuildTime=${BUILD_TIME}" \
    -o "${OUT_BIN}" ./cmd/bot/
  ```

### 3.3 产物矩阵、压缩包与随附元数据

| 目标平台 | `GOOS` | `GOARCH` | 包内可执行文件名 | Release 压缩包文件名 |
|---|---|---|---|---|
| Linux x86_64 | `linux` | `amd64` | `plumebot`（`0755`） | `plumebot_<tag>_linux_amd64.tar.gz` |
| Linux ARM64 | `linux` | `arm64` | `plumebot`（`0755`） | `plumebot_<tag>_linux_arm64.tar.gz` |
| Windows x86_64 | `windows` | `amd64` | `plumebot.exe` | `plumebot_<tag>_windows_amd64.zip` |
| Windows ARM64 | `windows` | `arm64` | `plumebot.exe` | `plumebot_<tag>_windows_arm64.zip` |

每次 Release 除上述 4 个压缩包外，同步生成并上传两个元数据文件：

1. **`checksums.txt`**：标准 `sha256sum` 格式，覆盖全部 4 个压缩包；
2. **`manifest.json`**：结构化版本清单，供镜像加速兜底链路在 `api.github.com` 不可达或触发匿名限流时读取完整发布信息与资产校验值：
   ```json
   {
     "tag_name": "v0.2.0",
     "published_at": "2026-11-26T12:00:00Z",
     "prerelease": false,
     "body": "Release notes...",
     "assets": [
       {
         "name": "plumebot_v0.2.0_windows_amd64.zip",
         "os": "windows",
         "arch": "amd64",
         "size": 12345678,
         "sha256": "...",
         "browser_download_url": "https://github.com/plumebot/plumeBot/releases/download/v0.2.0/plumebot_v0.2.0_windows_amd64.zip"
       }
     ]
   }
   ```

---

## 4. 总体架构与 DDD 分层

严格遵守 [CLAUDE.md](../CLAUDE.md) §5 分层规则与 §7 代码规则（`domain` 零第三方依赖、`entity` 不带 json tag、`service` 不 import `infra`、`handler/web` 依赖 `domain` 接口并经 `dto` 负责 JSON 序列化）。

### 4.1 依赖方向总图

```mermaid
flowchart TB
    Main["cmd/bot/main.go (CLI / 启动编排 / 优雅重启)"] --> Web["internal/handler/web (handler_system.go + dto + index.html)"]
    Main --> Svc["internal/service/update (UpdateService 实现)"]
    Main --> Infra["internal/infra/updater (UpdateProvider 实现)"]
    Main --> Cfg["pkg/config (UpdateConfig + AST 按需补全 + Validate)"]
    Main --> Ver["pkg/version (版本元数据 + SemVer 比较)"]
    Web --> Dom["internal/domain (UpdateService / UpdateProvider + entity)"]
    Svc --> Dom
    Svc --> Ver
    Infra --> Dom
    Infra --> Ver
```

### 4.2 新增与扩展模块清单

| 包 / 文件 | 职责与约束 |
|---|---|
| `pkg/version` | 承载 `ldflags` 注入变量 `Version`（默认 `"dev"`）、`Commit`、`BuildTime` 与 `Info()`；提供纯标准库 SemVer 解析/比较（`ParseSemver`、`CompareSemver`）。 |
| `pkg/config` | 扩展 `UpdateConfig` 与默认常量；实现 `data/.update_pending` 门控下的 `yaml.v3` AST 无损补全及 `Validate` 硬必填校验。 |
| `internal/domain/updater.go` | 定义 `UpdateProvider`（远端查询、下载、校验解压、预检、文件替换准备）与 `UpdateService`（版本查询、检查更新、发起更新、查询状态，供 `handler/web` 注入）。 |
| `internal/domain/entity/update.go` | 定义纯实体 `VersionInfo`、`ReleaseAsset`、`ReleaseInfo`、`UpdateStage`、`UpdateStatus`（零第三方 import、无 json tag）。 |
| `internal/domain/entity/errors.go` | 新增哨兵错误：`ErrUpdateDisabled`、`ErrUpdateInProgress`、`ErrNoUpgradeAvailable`、`ErrChecksumMismatch`、`ErrUpstreamUnavailable`。 |
| `internal/infra/updater/` | 实现 `domain.UpdateProvider`：GitHub Releases API 客户端、镜像兜底解析、流式下载进度上报、SHA256 校验、防 Zip Slip 解压、子进程 `--version` / `--check-config` 预检、`restart_unix.go` 与 `restart_windows.go`（build tag 隔离）。 |
| `internal/service/update/` | 实现 `domain.UpdateService`：5 分钟版本列表缓存、SemVer「仅升不降」过滤、防并发互斥锁、异步状态机流转、审计日志、写入 `data/.update_pending` 并触发主进程重启回调。 |
| `internal/handler/web/handler_system.go` | 挂载 `/api/v1/system/*`（JWT 鉴权组 `authed` 下），编排 `dto/request/system.go` 与 `dto/response/system.go`。 |
| `web/src/components/tabs/SystemTab.vue` | 「系统更新」Tab，Vue 3 + Vite 构建产物随归档包 `web/` 目录同步更新。 |

---

## 5. `config.yaml` 扫描校验与按需补全设计

### 5.1 新增 `update` 配置段

遵循 **B-006（双处同步）** 原则，新增字段需同步至 `pkg/config/config.default.yaml` 与根 `config.yaml` 模板说明：

```yaml
update:
  enabled: true                 # 是否启用在线更新；false → 禁用检查后触发升级
  repo: plumebot/plumeBot       # GitHub 仓库（owner/repo）；空 → plumebot/plumeBot
  proxy_url: ""                 # 可选 HTTP/HTTPS/SOCKS5 代理；非空时优先走代理
  mirrors: []                   # 兜底加速前缀列表（直连失败/超时按序回退，如 ["https://gh-proxy.com/"]）
  allow_prerelease: false       # 是否允许检查并更新到预发布版本
```

在 `pkg/config/config.go` 中定义默认常量 `DefaultUpdateRepo = "plumebot/plumeBot"`，并保持「消费方兜底、config 层不改写内存字段默认值」的现有纪律。

### 5.2 触发门控：仅更新后首次启动

1. 更新器在完成可执行文件替换、即将触发重启前，向数据目录写入标记文件 `data/.update_pending`（JSON 内容记录 `from_version`、`to_version`、`updated_at`）。
2. 新版进程启动执行配置加载时：
   - **日常普通启动（不存在 `data/.update_pending`）**：**绝不修改磁盘上的 `config.yaml`**，仅解析并执行必填校验，未配置的可选字段照常由各消费方使用默认常量兜底；
   - **更新后首次启动（存在 `data/.update_pending`）**：执行一次 AST 扫描与缺失必要字段补全；当配置补全并加载通过后立即删除 `data/.update_pending`。若用户已有 `config.yaml` 存在语法错误导致加载失败，则保留该标记以便用户修正语法后再次启动仍能完成补全。

### 5.3 基于 `yaml.v3` AST 的无损补全规则

直接复用 `go.mod` 中已存在的 `gopkg.in/yaml.v3`（`yaml.Node`），**严禁将 `Config` 结构体 `Marshal` 回写磁盘**（否则会丢失全部用户注释并把环境变量覆盖的 `api_key`/`self_id` 明文落盘）。

1. **格式预检**：用 `yaml.Unmarshal` 将用户 `config.yaml` 解析为 `yaml.Node`；若存在 YAML 语法错误，或根文档节点及父级节点不是预期的 `yaml.MappingNode`，立即返回带精确行号/路径的错误并中止启动，**绝不覆盖或清空用户文件**。
2. **仅补全必要键清单（`requiredAfterUpdateKeys`）**：
   - 维护一份显式的更新后必要键路径清单（如当前版本纳入 `update` 段关键路径，及后续版本迁移时新增的必要配置路径）；
   - 递归对比用户 AST 与嵌入的 `defaultConfigYAML` AST：
     - **仅当必要键在用户 AST 中完全缺失时**，从模板 AST 深拷贝对应的 key/value 节点（保留 `HeadComment`、`LineComment`、`FootComment`）插入父映射节点末尾；
     - **其他所有已有字段、用户空值、注释内容、切片/数组（如 `llm.models`、`tools.enabled`、`middleware.sensitive_words`）一律保持原样不动**；
     - 未列入必要键清单的可选新增字段不写入 `config.yaml`，继续由各消费方代码兜底默认值；
     - 全流程发生在环境变量覆盖（`PLUMEBOT_APIKEY_*` / `PLUMEBOT_SELFID`）**之前**。
3. **原子备份与落盘**：仅当本次确实补写了至少 1 个缺失键时，才先复制原文件生成 `config.yaml.bak`，再写入同目录临时文件 `config.yaml.tmp` 并原子重命名为 `config.yaml`，同时记录 `Info` 级日志列出补入的键路径。

### 5.4 硬必填校验与 CLI 干跑支持

- **`config.Validate(*Config)`**：校验无法通过默认常量安全兜底的硬约束：
  - `llm.models` 至少存在 1 条有效配置，且生效的 `chat_model`（空则取 `models[0]`）存在且 `model` 非空；
  - `control.mode` 非空时只允许 `mention` 或 `auto`；
  - `control.state.quiet_hours_start` / `quiet_hours_end` 非空时须符合 `HH:MM` 格式。
- **CLI 子标志（`cmd/bot/main.go`）**：
  - `--version`：输出当前版本、Commit、构建时间与 `GOOS/GOARCH` 后 `exit 0`；
  - `--check-config <path>`：以只读方式执行 YAML AST 语法校验、模拟缺失检查及 `config.Validate`（**不修改 `config.yaml`、不读写 SQLite、不连接 NapCat**），通过则 `exit 0`，失败打印精确错误并 `exit 1`。

---

## 6. 兜底网络加速、版本过滤与安全解压

### 6.1 元数据与下载两阶段回退策略

```mermaid
flowchart TD
    Q["请求版本元数据"] --> P{"配置了 proxy_url?"}
    P -- "是" --> A1["经代理访问 GitHub Releases API"]
    P -- "否" --> A2["直连访问 GitHub Releases API (超时 10s)"]
    A1 -- "成功" --> OK["返回 Release 列表"]
    A2 -- "成功" --> OK
    A2 -- "超时 / 失败 / 403 限流" --> M{"配置了 mirrors?"}
    M -- "是" --> M1["依次请求 mirror/releases/latest 解析 tag → 拉取 manifest.json"]
    M -- "否" --> ERR["返回 ErrUpstreamUnavailable"]
    M1 -- "任一成功" --> OK
    M1 -- "全部失败" --> ERR
```

- **版本列表检查**：
  - 主路径：`GET https://api.github.com/repos/<repo>/releases?per_page=20`；
  - 镜像兜底路径：当直连超时、网络不可达或触发 GitHub API 未认证限流（403/429）且 `len(mirrors) > 0` 时，按顺序尝试 `<mirror>/https://github.com/<repo>/releases/latest` 获取重定向目标 `<tag>`，随后拉取 `<mirror>/https://github.com/<repo>/releases/download/<tag>/manifest.json` 组装 `ReleaseInfo`。
- **资产下载回退**：
  - 下载 `checksums.txt`（若已从 `manifest.json` 获取 SHA256 则可直接复用）与目标平台压缩包时，若配置了 `proxy_url` 则优先走代理 Transport；否则先直连原始 GitHub 下载地址，失败或超时按序拼接 `<mirror>/<download_url>` 自动重试。
- **凭证脱敏**：`proxy_url` 若包含认证信息（如 `http://user:pass@host:port`），日志记录前必须剥离或掩码密码，严禁明文入日志（遵守架构 §17.5）。

### 6.2 「仅更新新版本」过滤规则

1. 排除 `draft == true` 的草稿版本；
2. 当 `update.allow_prerelease == false` 时，排除 `prerelease == true` 的预发布版本；
3. 按语义化版本比较 `CompareSemver(release.Tag, currentVersion) > 0`，仅保留**严格大于当前运行版本**的 Release 并按版本号降序排列；
4. 若当前版本为本地开发版 `"dev"`：版本列表接口仍允许查看远端已发布版本（供调试确认），但标注 `can_update = false`（原因：`dev 开发版本不支持在线覆盖更新`），`POST /api/v1/system/update` 直接拒绝并返回 `ErrUpdateDisabled`。

### 6.3 校验与解压安全

1. **下载落盘**：流式写入当前可执行文件**同目录**的临时压缩包（确保与目标路径同分区，避免跨卷 `Rename` 失败），实时汇报 `downloaded_bytes` / `total_bytes`。
2. **SHA256 强制校验**：计算压缩包实际 SHA256 并与 `checksums.txt` / `manifest.json` 比对（忽略大小写），不匹配立即删除临时文件并报 `ErrChecksumMismatch`。
3. **安全解压**：
   - 使用标准库 `archive/zip`（Windows）与 `compress/gzip` + `archive/tar`（Linux）；
   - 校验压缩包内路径不含 `..`、盘符或绝对路径（防 Zip Slip）；
   - 通过 `io.LimitReader` 限制单个可执行文件解压上限（如 `200 MiB`）与前端目录总量/文件数上限（`50 MiB` / `1000` 个文件），防压缩炸弹；
   - 仅提取白名单内单文件二进制到 `<exeDir>/<exeBase>.new`（Linux 赋权 `0755`）及 `web/**` 到同分区暂存目录 `.web.new/`（且强制校验 `web/index.html` 存在非空）。

---

## 7. 跨平台替换与自动重启机制

```mermaid
flowchart LR
    A["1. 同目录写入 .new 可执行文件"] --> B["2. 预检: .new --version & --check-config"]
    B --> C["3. 替换文件 (Linux Rename / Windows .old 两步替换)"]
    C --> D["4. 写入更新标记 data/.update_pending"]
    D --> E["5. 通知 main.go 优雅关闭 (web→插件→索引→SQLite→日志)"]
    E --> F["6. 拉起新版 (Linux syscall.Exec / Windows CREATE_NEW_CONSOLE)"]
```

### 7.1 替换前预检

1. **目录写权限检查**：在 `os.Executable()` 所在目录创建并立即删除临时探测文件，无写权限提前失败（避免下载几十 MB 后才发现无权限替换）；
2. **子进程干跑预检**：执行 `<exe>.new --version`（确认平台架构可执行）与 `<exe>.new --check-config <当前配置文件路径>`（超时 5s，确认新版本能正常解析现有配置）。任一步失败即删除 `<exe>.new` 与临时包并中止更新，原进程完全不受影响。

### 7.2 跨平台文件替换与遗留清理

目标路径通过 `os.Executable()` + `filepath.EvalSymlinks` 解析，**严格保留用户原有的可执行文件名**（无论是 `bot.exe`、`plumebot.exe` 还是 `bot-linux`）。

- **前端目录替换**：先将现有 `web/` 备份为 `web.old`（Windows 含短重试）并将 `.web.new/` 移入 `web/`；若后续二进制替换失败则自动联动回滚 `web.old` → `web/`。
- **Linux**：直接 `os.Rename(newPath, exePath)` 原子替换正在运行的二进制文件 inode。
- **Windows**：
  1. 若存在历史残留 `<exe>.old`，先尝试清理；
  2. 将正在运行的原文件重命名为 `<exe>.old`（Windows 允许重命名运行中的 `.exe`）；
  3. 将 `<exe>.new` 重命名为 `<exe>`；**若此步失败，立即把 `<exe>.old` 改回原名并联动回滚前端目录**；
  4. **启动清理**：新版进程每次启动初期容错清理同目录下的 `*.old`、`*.new`、`web.old` 与 `.web.new` 残留（若旧进程句柄尚未完全释放，可短间隔重试数次；失败仅记 Debug 日志，不阻断启动）。

### 7.3 优雅关闭、重启方式与端口漂移防护

1. **更新标记**：文件替换成功后，写入 `data/.update_pending`。
2. **响应窗口**：`service/update` 将状态切换为 `restarting` 后预留短暂窗口（约 500ms），确保前端最近一次状态轮询能够收到 `restarting` 状态，再向 `cmd/bot/main.go` 触发重启信号（`restartCh`）。
3. **严格清理顺序**：`main.go` 收到重启信号后，复用现有优雅退出顺序释放全部资源：
   - 先执行 `web.Shutdown()`（**释放 `admin.port` 如 9321 监听端口**）；
   - 再依次执行 `pluginSvc.Close()`（终止 go-plugin 子进程，防止孤儿进程）→ `recallIndexer.Close()` → `storageInfra.Close()`（释放 SQLite WAL 锁）→ `logger.Sync()`。
4. **平台重启策略**：
   - **Linux**：资源清理完毕后调用 `syscall.Exec(exePath, os.Args, os.Environ())` 原地替换进程映像（保持 PID 不变，兼容前台运行、`nohup` 与 `systemd`）；
   - **Windows（适配双击与命令行）**：资源清理完毕后通过 `exec.Command(exePath, os.Args[1:]...)` 启动新进程，继承原工作目录 `Dir` 与环境变量 `Env`，并在 `SysProcAttr.CreationFlags` 设置 `CREATE_NEW_CONSOLE`（`0x00000010`）；`cmd.Start()` 成功后旧进程立即退出：
     - **双击运行**：旧控制台窗口自动关闭，新版本在新控制台窗口 cleanly 拉起；
     - **命令行运行**：原终端干净退出并交还提示符，新进程在独立控制台稳定运行（运行日志统一落 `~/.plumebot/logs`，不依赖原终端会话）。
5. **端口漂移防护（修复 `main.go` 已知风险）**：
   - 现行 `newAdminWebServer` 在起始端口（默认 9321）被占用时会立即递增到 9322。若重启瞬间端口处于短暂释放期，新进程漂移到 9322 将导致浏览器停留在 9321 无法自动恢复。
   - **改进方案**：在 `newAdminWebServer` 针对 `startPort` 首次 `net.Listen` 失败时，先在短窗口内重试（如最多 5 次、每次间隔 300ms，总计 1.5s）等待旧进程释放套接字；仅当重试后仍被占用时才顺延 `port+1`。

---

## 8. 管理后端 HTTP API 与状态机设计

全部接口挂载在 `/api/v1/system` 下，并复用 `verifyAuth(mgr)` JWT 鉴权中间件与 `apiLimiter`（每 IP 限流）。

### 8.1 端点清单

| 方法与路径 | 说明 | 请求 / 响应要点 |
|---|---|---|
| `GET /api/v1/system/version` | 查询当前版本与更新能力 | 返回 `{ version, commit, build_time, os, arch, update_enabled, can_update, disable_reason }` |
| `GET /api/v1/system/releases` | 检查可用新版本（可选 `?refresh=true` 跳过 5 分钟缓存） | 返回 `{ current_version, latest_version, has_update, checked_at, source, items: [...] }`；`items` 仅包含 `> current_version` 的新版本（含 `tag, name, published_at, prerelease, body, asset_name, asset_size`） |
| `POST /api/v1/system/update` | 发起异步更新并重启 | 入参 `{ "tag": "v0.2.0" }`；立即返回当前 `UpdateStatus`。<br>错误映射：并发更新冲突 → HTTP 409 / `CodeConflict(4091)`；禁用或 `dev` → HTTP 403 / `CodeForbidden(4031)`；非法/非升级版本 → HTTP 400 / `CodeBadRequest(4001)` |
| `GET /api/v1/system/update/status` | 轮询当前更新任务状态 | 返回 `{ stage, target_tag, downloaded_bytes, total_bytes, progress_percent, message, error, started_at, updated_at }` |

### 8.2 更新状态机

```text
idle ──→ fetching ──→ downloading ──→ verifying ──→ prechecking ──→ applying ──→ restarting
  ▲         │              │              │              │              │
  └─────────┴──────────────┴──────────────┴──────────────┴──────────────┴──→ failed (可重新发起)
```

- 仅允许存在一个进行中的更新任务（内存互斥锁保护），处于非 `idle`/`failed` 状态时拒绝重复触发；
- 每次操作（检查强制刷新、触发更新、进入重启、更新失败）均经 `logger.From(ctx)` 记录审计日志，包含操作者 `username`、客户端 IP（`trace_id`）、原版本与目标版本。

---

## 9. 前端「系统更新」页面交互

在 [internal/handler/web/static/index.html](file:///D:/vscode/VsCodeWork/plumebot/internal/handler/web/static/index.html) 中保持纯原生 HTML/CSS/JS、单文件 `//go:embed`：

1. **导航入口**：在顶栏「更多 ▾」菜单中新增 `<a class="nv" data-tab="system" onclick="showTab('system')">系统更新</a>`（移动端汉堡抽屉同步生效）。
2. **当前版本信息区**：页面打开时调用 `GET /api/v1/system/version` 展示版本号、目标平台（`os/arch`）、Commit 与构建时间；若 `can_update === false`，展示明确的只读原因提示并禁用更新按钮。
3. **检查与选择更新**：点击「检查更新」调 `GET /api/v1/system/releases?refresh=true`，将返回的可升级新版本渲染为下拉选择框与版本更新日志（Release Notes）卡片，显示安装包文件名与大小；点击「更新并重启」弹出二次确认后调用 `POST /api/v1/system/update`。
4. **进度条与自动重连刷新**：
   - 更新发起后，每 `1000ms` 轮询 `GET /api/v1/system/update/status` 展示当前阶段文案与下载百分比进度条；
   - 当检测到 `stage === "restarting"`，或轮询请求因旧进程关闭短暂出现网络错误时，界面切换为「正在重启新版服务，请稍候…」状态，转为每 `1500ms` 轮询 `GET /ping`（超时上限 60s）；
   - `/ping` 恢复 HTTP 200 后，再请求一次 `GET /api/v1/system/version` 核对版本号是否已更新为 `target_tag`，确认后提示「更新成功」并调用 `location.reload()` 重新加载新版内置前端页面。

---

## 10. 安全与可靠性考虑

1. **分支门控防误发**：CI 强校验 `v*` Tag 必须为 `origin/main` 祖先提交，杜绝实验分支 Tag 流入生产更新渠道；
2. **完整性强制校验**：强制校验下载压缩包的 SHA256，校验失败绝不解压或替换；
3. **路径安全与解压限制**：防 Zip Slip 路径穿越与 `io.LimitReader` 解压上限防炸弹，仅提取单个主程序二进制；
4. **子进程干跑保护**：替换前必须通过新二进制的 `--version` 与 `--check-config` 预检，防止损坏包或配置不兼容导致重启变砖；
5. **配置安全隔离**：`yaml.Node` AST 补全仅在更新后首次启动且缺少必要键时触发，严格在环境变量覆盖前操作，绝不回写 `PLUMEBOT_APIKEY_*` 或 `PLUMEBOT_SELFID` 到磁盘；改动前自动留存 `config.yaml.bak`；
6. **回滚兜底**：Windows 下 `.old` → 新文件替换失败立即回滚 `.old`；所有更新接口均受 JWT 鉴权与每 IP 限流保护。

---

## 11. 测试与验证要点

- **`pkg/version` 单测**：SemVer 解析（带/不带 `v` 前缀、prerelease、非法字符串）、升级大小比较（严格大于/等于/降级拒绝）。
- **`pkg/config` 单测**：
  - 无 `data/.update_pending` 时加载已存在的 `config.yaml`，断言文件字节内容与修改时间零变化；
  - 有 `data/.update_pending` 且缺少必要键时，断言补全节点且原有注释、空值、自定义数组与顺序完整保留，不泄露环境变量密钥，并生成 `.bak` 且清除标记文件；
  - 损坏 YAML 格式报错且不覆盖原文件、保留标记文件；
  - `Validate` 对缺少 `models` / `chat_model` 指向无效 / 非法 `mode` / 非法 `HH:MM` 返回明确错误。
- **`internal/infra/updater` & `internal/service/update` 单测**：
  - `httptest` 模拟 GitHub API 成功、直连失败/403 自动切换 `mirrors` 拉取 `releases/latest` + `manifest.json`；
  - SHA256 校验通过/篡改失败、Zip Slip 恶意条目拒绝、`.zip` 与 `.tar.gz` 正确提取；
  - 仅返回新版本过滤、`dev` 版本禁止更新、并发更新互斥锁返回 `ErrUpdateInProgress`；
  - Windows 两步重命名模拟与失败回滚测试。
- **`internal/handler/web` 单测**：`GET /system/version`、`/system/releases`、`/system/update`、`/system/update/status` 的 JWT 4011 拦截、4001/4031/4091 错误映射与包络结构验证。
- **全量命令验证**：每完成一个子任务均执行 `go build ./... && go vet ./... && go test -race ./...`。

---

## 12. 决策记录（已全部定案）

| 项 | 问题 | 定案 |
|---|---|---|
| A | CI 触发与分支范围 | **仅 `main` 分支打 `v*` Tag 触发构建发布**（工作流校验 commit 属 `origin/main` 祖先），构建 `linux/windows × amd64/arm64` |
| B | Release 产物形态 | **压缩包**（Linux `.tar.gz` + Windows `.zip`）+ `checksums.txt` + `manifest.json` |
| C | 网络加速策略 | **需要配置兜底加速**：`update.proxy_url` + `update.mirrors[]`（API 失败时经镜像跳转 `releases/latest` + `manifest.json` 兜底） |
| D | 更新版本方向 | **仅更新新版本**（严格高于当前 SemVer；不支持降级；`dev` 禁止覆盖更新） |
| E | Windows 运行与重启方式 | **适配双击与命令行**：优雅关闭清理后以 `CREATE_NEW_CONSOLE` 拉起新 `.exe` 并退出旧进程；Linux 走 `syscall.Exec` |
| F | 配置修改时机与范围 | **仅更新后首次启动（`data/.update_pending`）且缺少更新后必要字段时**，用 `yaml.v3` AST 无损补全；不对其他字段做更改，常规启动绝不改文件，缺省项继续走消费方默认值兜底 |
| G | 端口漂移防护 | 旧进程先 `web.Shutdown` 再重启 + 新进程对起始端口 `startPort` 短重试（5 × 300ms）后再递增 |
| H | HTTP API 鉴权 | 全部 `/api/v1/system/*` 挂载在现有 JWT `authed` 组下，仅 `/ping` 保持免鉴权供重启探活 |

---

## 13. roadmap 承接拆解

在 [roadmap.md](roadmap.md) 新增「第八阶段｜自动更新与发布」，拆分为 4 个独立可验收任务（严格遵守一次一个任务原则）：

1. **P8-001**：版本元数据（`pkg/version`）、`--version`/`--check-config` CLI 标志与 GitHub Actions `main` 分支 4 平台 Release 工作流；
2. **P8-002**：`pkg/config` 新增 `update` 段（B-006 双处同步）与更新后首启 `yaml.v3` AST 无损按需补全 + 硬必填校验；
3. **P8-003**：`domain` / `infra/updater` / `service/update` 自更新引擎、镜像兜底、安全解压预检、`main.go` 跨平台优雅重启与起始端口短重试；
4. **P8-004**：`handler/web` 系统更新 API + `static/index.html`「系统更新」页面（版本查看、选择更新、进度轮询与重启自动刷新）。
