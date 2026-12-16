# PlumeBot Windows 交互式用户部署脚本（已有 SSL + sites-available 软链接至 sites-enabled + 一户一目录一端口）
# 用法：
#   powershell -ExecutionPolicy Bypass -File deploy\deploy-user.ps1
# 可选提前设置环境变量作为默认值（开户时直接回车复用）：
#   $env:PLUMEBOT_DEPLOY_DIR = "C:\plumebot"
#   $env:NGINX_SSL_CERT      = "C:/nginx/ssl/fullchain.pem"
#   $env:NGINX_SSL_KEY       = "C:/nginx/ssl/privkey.pem"
#   $env:NGINX_SITES_DIR     = "C:\nginx\conf\sites-available"
#   $env:NGINX_LINK_DIR      = "C:\nginx\conf\sites-enabled"

$ErrorActionPreference = 'Stop'

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$RepoRoot = Split-Path -Parent $ScriptDir
$NginxTpl = Join-Path $ScriptDir 'nginx.conf.template'
$Utf8NoBom = New-Object System.Text.UTF8Encoding($false)

$DefaultBaseDir   = if ($env:PLUMEBOT_DEPLOY_DIR) { $env:PLUMEBOT_DEPLOY_DIR } else { 'C:\plumebot' }
$DefaultSslCert   = if ($env:NGINX_SSL_CERT)      { $env:NGINX_SSL_CERT }      else { 'C:/nginx/ssl/fullchain.pem' }
$DefaultSslKey    = if ($env:NGINX_SSL_KEY)       { $env:NGINX_SSL_KEY }       else { 'C:/nginx/ssl/privkey.pem' }
$DefaultSitesDir  = if ($env:NGINX_SITES_DIR)     { $env:NGINX_SITES_DIR }     else { 'C:\nginx\conf\sites-available' }
$DefaultLinkDir   = if ($env:NGINX_LINK_DIR)      { $env:NGINX_LINK_DIR }      else { 'C:\nginx\conf\sites-enabled' }

function Write-Info([string]$Msg) {
    Write-Host "[INFO] $Msg" -ForegroundColor Cyan
}

function Write-WarnMsg([string]$Msg) {
    Write-Host "[WARN] $Msg" -ForegroundColor Yellow
}

function Exit-WithError([string]$Msg) {
    Write-Host "[ERROR] $Msg" -ForegroundColor Red
    exit 1
}

function Write-Utf8LfFile([string]$Path, [string]$Content) {
    $normalized = $Content -replace "`r`n", "`n"
    [System.IO.File]::WriteAllText($Path, $normalized, $Utf8NoBom)
}

function New-RandomHexToken([int]$ByteCount = 12) {
    $bytes = New-Object byte[] $ByteCount
    $rng = New-Object System.Security.Cryptography.RNGCryptoServiceProvider
    try {
        $rng.GetBytes($bytes)
    } finally {
        $rng.Dispose()
    }
    return ([System.BitConverter]::ToString($bytes) -replace '-', '').ToLowerInvariant()
}

function Mask-Secret([string]$Val) {
    if ([string]::IsNullOrEmpty($Val)) {
        return '(未填写)'
    }
    if ($Val.Length -le 6) {
        return '******'
    }
    return $Val.Substring(0, 3) + '****' + $Val.Substring($Val.Length - 3)
}

function Test-TenantName([string]$Name) {
    if ([string]::IsNullOrWhiteSpace($Name)) { return $false }
    return ($Name -cmatch '^[a-z0-9][a-z0-9-]{0,30}[a-z0-9]$') -or ($Name -cmatch '^[a-z0-9]$')
}

function Test-DomainName([string]$Domain) {
    if ([string]::IsNullOrWhiteSpace($Domain)) { return $false }
    return $Domain -match '^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)+$'
}

function Test-ValidPort([string]$RawPort) {
    $p = 0
    if (-not [int]::TryParse($RawPort, [ref]$p)) { return $false }
    return ($p -ge 1024 -and $p -le 65535)
}

function Test-DateString([string]$RawDate) {
    if ($RawDate -notmatch '^\d{4}-\d{2}-\d{2}$') { return $false }
    $dt = [datetime]::MinValue
    return [datetime]::TryParseExact(
        $RawDate,
        'yyyy-MM-dd',
        [System.Globalization.CultureInfo]::InvariantCulture,
        [System.Globalization.DateTimeStyles]::None,
        [ref]$dt
    )
}

function Read-EnvValue([string]$EnvFile, [string]$Key) {
    if (-not (Test-Path -LiteralPath $EnvFile)) { return '' }
    $prefix = "$Key="
    foreach ($line in [System.IO.File]::ReadAllLines($EnvFile, $Utf8NoBom)) {
        if ($line.StartsWith($prefix, [System.StringComparison]::Ordinal)) {
            return $line.Substring($prefix.Length).TrimEnd("`r")
        }
    }
    return ''
}

function Get-ListeningPorts() {
    $set = New-Object 'System.Collections.Generic.HashSet[int]'
    try {
        $listeners = [System.Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners()
        foreach ($ep in $listeners) {
            [void]$set.Add($ep.Port)
        }
    } catch {
        # 忽略个别受限环境读取失败
    }
    return $set
}

function Test-PortUsed([string]$BaseDir, [int]$Port, $ListeningSet) {
    if ($null -ne $ListeningSet -and $ListeningSet.Contains($Port)) {
        return $true
    }
    if (Test-Path -LiteralPath $BaseDir) {
        $dirs = Get-ChildItem -LiteralPath $BaseDir -Directory -ErrorAction SilentlyContinue
        foreach ($d in $dirs) {
            $envFile = Join-Path $d.FullName '.env'
            foreach ($k in @('PLUMEBOT_ADMIN_PORT', 'NAPCAT_WS_PORT', 'NAPCAT_WEBUI_PORT')) {
                $val = Read-EnvValue $envFile $k
                $parsed = 0
                if ([int]::TryParse($val, [ref]$parsed) -and $parsed -eq $Port) {
                    return $true
                }
            }
        }
    }
    return $false
}

function Find-NextFreePort([string]$BaseDir, [int]$StartPort, $ListeningSet) {
    $p = $StartPort
    while ($p -le 65000) {
        if (-not (Test-PortUsed $BaseDir $p $ListeningSet)) {
            return $p
        }
        $p++
    }
    return $StartPort
}

function Prompt-WithDefault([string]$Label, [string]$DefaultVal) {
    if ([string]::IsNullOrEmpty($DefaultVal)) {
        $raw = Read-Host "$Label (可留空回车)"
    } else {
        $raw = Read-Host "$Label [默认: $DefaultVal]"
    }
    if ([string]::IsNullOrWhiteSpace($raw)) {
        return $DefaultVal
    }
    return $raw.Trim()
}

function Prompt-Secret([string]$Label, [string]$Hint) {
    $promptText = if ([string]::IsNullOrEmpty($Hint)) { "$Label (输入不回显，可留空回车)" } else { "$Label [$Hint]" }
    $sec = Read-Host $promptText -AsSecureString
    $bstr = [System.IntPtr]::Zero
    try {
        $bstr = [System.Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec)
        return [System.Runtime.InteropServices.Marshal]::PtrToStringBSTR($bstr)
    } finally {
        if ($bstr -ne [System.IntPtr]::Zero) {
            [System.Runtime.InteropServices.Marshal]::ZeroFreeBSTR($bstr)
        }
    }
}

function Get-OneBotComposeYaml() {
    return @'
services:
  napcat:
    image: mlikiowa/napcat-docker@sha256:85825671fd536e7a46ccf5472fd7efae7053150ec1042ae4c4f1e0fb62f815fd
    restart: unless-stopped
    environment:
      ACCOUNT: "${PLUMEBOT_SELFID:-${ACCOUNT:-}}"
      MODE: ws
      WS_ENABLE: "true"
      WEBUI_TOKEN: "${WEBUI_TOKEN:-}"
      TZ: "${TZ:-Asia/Shanghai}"
    ports:
      - "127.0.0.1:${NAPCAT_WS_PORT}:3001"
      - "127.0.0.1:${NAPCAT_WEBUI_PORT}:6099"
    volumes:
      - ./napcat/config:/app/napcat/config
      - ./napcat/qq:/root/.config/QQ
    networks:
      internal:
        aliases:
          - napcat
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"

  plumebot:
    image: ${PLUMEBOT_IMAGE:-plumebot:latest}
    restart: unless-stopped
    depends_on:
      - napcat
    environment:
      TZ: "${TZ:-Asia/Shanghai}"
      PLUMEBOT_ADMIN_HOST: "0.0.0.0"
      PLUMEBOT_ONEBOT_WS_URL: "${PLUMEBOT_ONEBOT_WS_URL:-ws://napcat:3001}"
      PLUMEBOT_SELFID: "${PLUMEBOT_SELFID:-}"
      PLUMEBOT_APIKEY_CHAT: "${PLUMEBOT_APIKEY_CHAT:-}"
      PLUMEBOT_APIKEY_VISION: "${PLUMEBOT_APIKEY_VISION:-}"
      PLUMEBOT_UPDATE_ENABLED: "false"
      PLUMEBOT_LOG_STDOUT: "true"
    ports:
      - "127.0.0.1:${PLUMEBOT_ADMIN_PORT}:9321"
    volumes:
      - ./config:/app/config
      - ./data:/app/data
      - ./logs:/app/logs
      - ./plugins:/app/plugins
    networks:
      - internal
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"

networks:
  internal:
    driver: bridge
'@
}

function Get-QQBotComposeYaml() {
    return @'
services:
  plumebot:
    image: ${PLUMEBOT_IMAGE:-plumebot:latest}
    restart: unless-stopped
    environment:
      TZ: "${TZ:-Asia/Shanghai}"
      PLUMEBOT_ADMIN_HOST: "0.0.0.0"
      PLUMEBOT_QQBOT_APPID: "${PLUMEBOT_QQBOT_APPID:-}"
      PLUMEBOT_QQBOT_SECRET: "${PLUMEBOT_QQBOT_SECRET:-}"
      PLUMEBOT_APIKEY_CHAT: "${PLUMEBOT_APIKEY_CHAT:-}"
      PLUMEBOT_APIKEY_VISION: "${PLUMEBOT_APIKEY_VISION:-}"
      PLUMEBOT_UPDATE_ENABLED: "false"
      PLUMEBOT_LOG_STDOUT: "true"
    ports:
      - "127.0.0.1:${PLUMEBOT_ADMIN_PORT}:9321"
    volumes:
      - ./config:/app/config
      - ./data:/app/data
      - ./logs:/app/logs
      - ./plugins:/app/plugins
    networks:
      - internal
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"

networks:
  internal:
    driver: bridge
'@
}

function Render-NginxHttpsConf([string]$TplPath, [string]$Tenant, [string]$Domain, [string]$Port, [string]$SslCert, [string]$SslKey) {
    $raw = [System.IO.File]::ReadAllText($TplPath, $Utf8NoBom)
    $normCert = ($SslCert -replace '\\', '/')
    $normKey  = ($SslKey  -replace '\\', '/')
    $rendered = $raw.Replace('{{TENANT_NAME}}', $Tenant)
    $rendered = $rendered.Replace('{{DOMAIN}}', $Domain)
    $rendered = $rendered.Replace('{{ADMIN_PORT}}', $Port)
    $rendered = $rendered.Replace('{{SSL_CERT}}', $normCert)
    $rendered = $rendered.Replace('{{SSL_KEY}}', $normKey)
    return $rendered
}

function Render-NginxHttpConf([string]$Domain, [string]$Port) {
    return @"
server {
    listen 80;
    server_name $Domain;

    location / {
        proxy_pass http://127.0.0.1:$Port;
        proxy_http_version 1.1;

        proxy_set_header Host `$host;
        proxy_set_header X-Real-IP `$remote_addr;
        proxy_set_header X-Forwarded-For `$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto `$scheme;

        proxy_set_header Upgrade `$http_upgrade;
        proxy_set_header Connection "upgrade";

        proxy_read_timeout 120s;
        client_max_body_size 20m;
    }
}
"@
}

# --- 主流程 ---
if (-not (Get-Command docker -ErrorAction SilentlyContinue)) {
    Exit-WithError '未检测到 docker 命令，请先安装并启动 Docker Desktop。'
}
if (-not (Test-Path -LiteralPath $NginxTpl)) {
    Exit-WithError "找不到 Nginx 模板文件: $NginxTpl"
}

Write-Host '============================================================'
Write-Host ' PlumeBot Windows 交互式用户部署向导（Nginx SSL + 软链接）'
Write-Host '============================================================'

# 1. 用户名称
$tenantName = ''
while ($true) {
    $tenantName = (Read-Host '1. 请输入用户名称（小写字母/数字/连字符，如 u001）').Trim()
    if (Test-TenantName $tenantName) { break }
    Write-Host '   [!] 名称非法，仅允许 1~32 位小写字母、数字和连字符，且首尾不能为连字符。' -ForegroundColor Yellow
}

# 2. 部署根目录
$baseDir = (Prompt-WithDefault '2. 请输入部署根目录' $DefaultBaseDir).TrimEnd('\', '/')
if ([string]::IsNullOrWhiteSpace($baseDir)) { $baseDir = $DefaultBaseDir }
$userDir = Join-Path $baseDir $tenantName
if (Test-Path -LiteralPath $userDir) {
    Exit-WithError "目标用户目录已存在: $userDir （为防止覆盖数据，已终止）"
}

# 3. 绑定域名
$domain = ''
while ($true) {
    $domain = (Read-Host "3. 请输入绑定域名（如 $tenantName.bot.example.com）").Trim()
    if (Test-DomainName $domain) { break }
    Write-Host '   [!] 域名格式非法，请勿包含 http://、端口或路径。' -ForegroundColor Yellow
}

# 4. 运行模式
$mode = 'onebot'
while ($true) {
    Write-Host '4. 请选择运行模式:'
    Write-Host '   1) onebot — NapCat + PlumeBot（普通 QQ 号扫码挂机，默认）'
    Write-Host '   2) qqbot  — 仅 PlumeBot（QQ 官方机器人 AppID/Secret，不启 NapCat）'
    $modeChoice = (Read-Host '   请输入选项 [默认: 1]').Trim()
    if ([string]::IsNullOrEmpty($modeChoice) -or $modeChoice -eq '1' -or $modeChoice -eq 'onebot') {
        $mode = 'onebot'; break
    } elseif ($modeChoice -eq '2' -or $modeChoice -eq 'qqbot') {
        $mode = 'qqbot'; break
    }
    Write-Host '   [!] 请输入 1 或 2。' -ForegroundColor Yellow
}

# 5. 管理后台端口 PLUMEBOT_ADMIN_PORT
$listeningSet = Get-ListeningPorts
$suggestedAdminPort = Find-NextFreePort $baseDir 19321 $listeningSet
$adminPort = ''
while ($true) {
    $adminPort = Prompt-WithDefault '5. 请输入管理后台本机映射端口 (PLUMEBOT_ADMIN_PORT)' "$suggestedAdminPort"
    if ((Test-ValidPort $adminPort) -and -not (Test-PortUsed $baseDir ([int]$adminPort) $listeningSet)) {
        break
    }
    Write-Host '   [!] 端口无效或已被占用，请更换 1024~65535 内的空闲端口。' -ForegroundColor Yellow
}

# 6. 模式专属环境变量
$selfId = ''
$webuiToken = ''
$napcatWsPort = ''
$napcatWebuiPort = ''
$qqbotAppId = ''
$qqbotSecret = ''

if ($mode -eq 'onebot') {
    $selfId = Prompt-WithDefault '6a. 请输入机器人 QQ 号 (PLUMEBOT_SELFID，可留空由客户扫码登录)' ''
    $webuiToken = Prompt-Secret '6b. 请输入 NapCat WebUI 密码 (WEBUI_TOKEN)' '留空自动生成随机密码'
    if ([string]::IsNullOrEmpty($webuiToken)) {
        $webuiToken = New-RandomHexToken 12
    }
    $suggestedWsPort = Find-NextFreePort $baseDir 13001 $listeningSet
    while ($true) {
        $napcatWsPort = Prompt-WithDefault '6c. 请输入 NapCat WS 端口 (NAPCAT_WS_PORT)' "$suggestedWsPort"
        if ((Test-ValidPort $napcatWsPort) -and ($napcatWsPort -ne $adminPort) -and -not (Test-PortUsed $baseDir ([int]$napcatWsPort) $listeningSet)) {
            break
        }
        Write-Host '   [!] 端口无效或冲突，请更换。' -ForegroundColor Yellow
    }
    $suggestedWebuiPort = Find-NextFreePort $baseDir 16099 $listeningSet
    while ($true) {
        $napcatWebuiPort = Prompt-WithDefault '6d. 请输入 NapCat WebUI 端口 (NAPCAT_WEBUI_PORT)' "$suggestedWebuiPort"
        if ((Test-ValidPort $napcatWebuiPort) -and ($napcatWebuiPort -ne $adminPort) -and ($napcatWebuiPort -ne $napcatWsPort) -and -not (Test-PortUsed $baseDir ([int]$napcatWebuiPort) $listeningSet)) {
            break
        }
        Write-Host '   [!] 端口无效或冲突，请更换。' -ForegroundColor Yellow
    }
} else {
    $qqbotAppId = Prompt-WithDefault '6a. 请输入 QQBot AppID (PLUMEBOT_QQBOT_APPID，可留空进网页填)' ''
    $qqbotSecret = Prompt-Secret '6b. 请输入 QQBot AppSecret (PLUMEBOT_QQBOT_SECRET)' '可留空进网页填'
}

# 7. 通用环境变量
$imageName    = Prompt-WithDefault '7a. 请输入 PlumeBot 镜像名称 (PLUMEBOT_IMAGE)' 'plumebot:latest'
$apikeyChat   = Prompt-Secret      '7b. 请输入对话模型 API Key (PLUMEBOT_APIKEY_CHAT)' '可留空进网页填'
$apikeyVision = Prompt-Secret      '7c. 请输入视觉模型 API Key (PLUMEBOT_APIKEY_VISION)' '可留空'
$tzVal        = Prompt-WithDefault '7d. 请输入时区 (TZ)' 'Asia/Shanghai'

# 8. 可选到期日期
$expireDate = ''
while ($true) {
    $expireDate = Prompt-WithDefault '8. 请输入到期日期 (YYYY-MM-DD，写入 expire 文件；留空不设)' ''
    if ([string]::IsNullOrEmpty($expireDate) -or (Test-DateString $expireDate)) {
        break
    }
    Write-Host '   [!] 日期格式错误，应为 YYYY-MM-DD（例如 2027-01-16）。' -ForegroundColor Yellow
}

# 9. SSL 证书配置
$enableSsl = $true
$sslCert = ''
$sslKey  = ''
$sslChoice = (Read-Host '9. 是否启用已有 SSL 证书 (HTTPS)? [Y/n]').Trim()
if ($sslChoice -match '^[Nn]$') {
    $enableSsl = $false
} else {
    while ([string]::IsNullOrWhiteSpace($sslCert)) {
        $sslCert = Prompt-WithDefault '   9a. 请输入 ssl_certificate 公钥路径' $DefaultSslCert
    }
    while ([string]::IsNullOrWhiteSpace($sslKey)) {
        $sslKey = Prompt-WithDefault '   9b. 请输入 ssl_certificate_key 私钥路径' $DefaultSslKey
    }
    if (-not (Test-Path -LiteralPath $sslCert)) {
        Write-WarnMsg "当前未找到证书文件 $sslCert（若在它处或稍后放置可忽略）"
    }
    if (-not (Test-Path -LiteralPath $sslKey)) {
        Write-WarnMsg "当前未找到私钥文件 $sslKey（若在它处或稍后放置可忽略）"
    }
}

# 10. 软链接部署到 Nginx sites-available -> sites-enabled
$installNginx = $true
$sitesDir = $DefaultSitesDir
$linkDir  = $DefaultLinkDir
$confFilename = "plumebot-$tenantName.conf"
$nginxChoice = (Read-Host '10. 是否写入 sites-available 并创建软链接到 sites-enabled（随后校验并重载 Nginx）? [Y/n]').Trim()
if ($nginxChoice -match '^[Nn]$') {
    $installNginx = $false
} else {
    $sitesDir = (Prompt-WithDefault '    10a. 实体配置存放目录 (sites-available)' $sitesDir).TrimEnd('\', '/')
    $linkDir  = (Prompt-WithDefault '    10b. 软链接目标目录 (sites-enabled / conf.d)' $linkDir).TrimEnd('\', '/')
}
$sitesFile = Join-Path $sitesDir $confFilename
$linkFile  = Join-Path $linkDir $confFilename

Write-Host ''
Write-Host '-------------------- 部署参数确认 --------------------'
Write-Host " 用户名称         : $tenantName"
Write-Host " 部署目录         : $userDir"
Write-Host " 绑定域名         : $domain"
Write-Host " 运行模式         : $mode"
Write-Host " 镜像名称         : $imageName"
Write-Host " 管理后台映射     : 127.0.0.1:${adminPort} -> 9321"
if ($mode -eq 'onebot') {
    Write-Host " 机器人 QQ 号     : $(if ($selfId) { $selfId } else { '(未填写)' })"
    Write-Host " NapCat WS 端口   : 127.0.0.1:${napcatWsPort} -> 3001"
    Write-Host " NapCat WebUI     : 127.0.0.1:${napcatWebuiPort} -> 6099"
    Write-Host " WEBUI_TOKEN      : $(Mask-Secret $webuiToken)"
} else {
    Write-Host " QQBot AppID      : $(if ($qqbotAppId) { $qqbotAppId } else { '(未填写)' })"
    Write-Host " QQBot Secret     : $(Mask-Secret $qqbotSecret)"
}
Write-Host " APIKEY_CHAT      : $(Mask-Secret $apikeyChat)"
Write-Host " APIKEY_VISION    : $(Mask-Secret $apikeyVision)"
Write-Host " 时区 (TZ)        : $tzVal"
Write-Host " 到期日期         : $(if ($expireDate) { $expireDate } else { '(不限制)' })"
if ($enableSsl) {
    Write-Host " HTTPS / SSL      : 启用 ($sslCert / $sslKey)"
} else {
    Write-Host ' HTTPS / SSL      : 关闭 (仅 HTTP 80)'
}
if ($installNginx) {
    Write-Host " Nginx 实体配置   : $sitesFile"
    Write-Host " Nginx 软链接     : $linkFile -> $sitesFile"
} else {
    Write-Host " Nginx 配置输出   : $(Join-Path $userDir 'nginx.conf') (暂不链接)"
}
Write-Host '------------------------------------------------------'

$confirm = (Read-Host '确认创建目录并启动容器吗? [Y/n]').Trim()
if (-not [string]::IsNullOrEmpty($confirm) -and $confirm -notmatch '^[Yy]$') {
    Write-Host '已取消部署。'
    exit 0
}

# 检查镜像是否存在
$prevEap = $ErrorActionPreference
$ErrorActionPreference = 'Continue'
& docker image inspect $imageName *> $null
$imgExit = $LASTEXITCODE
$ErrorActionPreference = $prevEap
if ($imgExit -ne 0) {
    Write-WarnMsg "本机尚未发现镜像: $imageName"
    $buildAns = (Read-Host "是否立即从当前仓库 ($RepoRoot) 构建 $imageName? [Y/n]").Trim()
    if ([string]::IsNullOrEmpty($buildAns) -or $buildAns -match '^[Yy]$') {
        Write-Info "开始构建镜像 $imageName ..."
        & docker build -t $imageName $RepoRoot
        if ($LASTEXITCODE -ne 0) { Exit-WithError 'docker build 失败。' }
    } else {
        Exit-WithError "缺少镜像 $imageName，请先构建或拉取后再运行本脚本。"
    }
}

# 创建目录
Write-Info "创建用户目录: $userDir"
$subDirs = @('config', 'data', 'logs', 'plugins')
if ($mode -eq 'onebot') {
    $subDirs += @('napcat\config', 'napcat\qq')
}
foreach ($sub in $subDirs) {
    [void](New-Item -ItemType Directory -Path (Join-Path $userDir $sub) -Force)
}

# 写入 .env（无 BOM UTF-8 + LF）
$envPairs = @(
    @('COMPOSE_PROJECT_NAME', "pb-$tenantName"),
    @('TENANT_NAME', $tenantName),
    @('DOMAIN', $domain),
    @('TENANT_MODE', $mode),
    @('PLUMEBOT_IMAGE', $imageName),
    @('TZ', $tzVal),
    @('PLUMEBOT_ADMIN_PORT', $adminPort),
    @('PLUMEBOT_APIKEY_CHAT', $apikeyChat),
    @('PLUMEBOT_APIKEY_VISION', $apikeyVision)
)
if ($mode -eq 'onebot') {
    $envPairs += @(
        @('PLUMEBOT_ONEBOT_WS_URL', 'ws://napcat:3001'),
        @('PLUMEBOT_SELFID', $selfId),
        @('WEBUI_TOKEN', $webuiToken),
        @('NAPCAT_WS_PORT', $napcatWsPort),
        @('NAPCAT_WEBUI_PORT', $napcatWebuiPort)
    )
} else {
    $envPairs += @(
        @('PLUMEBOT_QQBOT_APPID', $qqbotAppId),
        @('PLUMEBOT_QQBOT_SECRET', $qqbotSecret)
    )
}

$envLines = New-Object 'System.Collections.Generic.List[string]'
foreach ($pair in $envPairs) {
    $cleanVal = ($pair[1] -replace "[`r`n]", '')
    $envLines.Add("$($pair[0])=$cleanVal")
}
$envFilePath = Join-Path $userDir '.env'
Write-Utf8LfFile $envFilePath (($envLines -join "`n") + "`n")

# 写入 docker-compose.yml
$composePath = Join-Path $userDir 'docker-compose.yml'
if ($mode -eq 'onebot') {
    Write-Utf8LfFile $composePath ((Get-OneBotComposeYaml) + "`n")
} else {
    Write-Utf8LfFile $composePath ((Get-QQBotComposeYaml) + "`n")
}

# 写入 expire 文件
if (-not [string]::IsNullOrEmpty($expireDate)) {
    Write-Utf8LfFile (Join-Path $userDir 'expire') ($expireDate + "`n")
}

# 渲染 Nginx 配置
$localNginxConf = Join-Path $userDir 'nginx.conf'
if ($enableSsl) {
    $nginxContent = Render-NginxHttpsConf $NginxTpl $tenantName $domain $adminPort $sslCert $sslKey
} else {
    $nginxContent = Render-NginxHttpConf $domain $adminPort
}
Write-Utf8LfFile $localNginxConf ($nginxContent + "`n")

# 安装 sites-available + 软链接到 sites-enabled（支持非管理员降级复制 + 校验失败回滚）
$nginxLinked = $false
if ($installNginx) {
    Write-Info "写入 Nginx 实体配置: $sitesFile"
    [void](New-Item -ItemType Directory -Path $sitesDir -Force)
    [void](New-Item -ItemType Directory -Path $linkDir -Force)
    Copy-Item -LiteralPath $localNginxConf -Destination $sitesFile -Force

    Write-Info "创建软链接: $linkFile -> $sitesFile"
    try {
        [void](New-Item -ItemType SymbolicLink -Path $linkFile -Target $sitesFile -Force)
        $nginxLinked = $true
    } catch {
        Write-WarnMsg "创建符号链接失败（Windows 非管理员权限或未开启开发者模式常见限制）: $($_.Exception.Message)"
        $fallbackCopy = (Read-Host '是否改为直接复制配置文件到目标目录? [Y/n]').Trim()
        if ([string]::IsNullOrEmpty($fallbackCopy) -or $fallbackCopy -match '^[Yy]$') {
            Copy-Item -LiteralPath $sitesFile -Destination $linkFile -Force
            $nginxLinked = $true
        } else {
            Write-WarnMsg "已跳过 Nginx 链接安装，实体配置保留在 $sitesFile"
        }
    }

    if ($nginxLinked) {
        $nginxCmd = Get-Command nginx -ErrorAction SilentlyContinue
        if ($nginxCmd) {
            Write-Info '校验 Nginx 配置...'
            & nginx -t
            if ($LASTEXITCODE -ne 0) {
                Write-WarnMsg "nginx -t 校验失败！正在回滚删除 $linkFile ，保护线上站点不受影响..."
                Remove-Item -LiteralPath $linkFile -Force -ErrorAction SilentlyContinue
                Exit-WithError "Nginx 配置校验未通过，请检查证书路径或 $sitesFile 后重试。"
            }
            Write-Info '重载 Nginx...'
            & nginx -s reload
            if ($LASTEXITCODE -ne 0) {
                Write-WarnMsg 'nginx -s reload 返回非 0，请检查 Nginx 服务状态或手动重载。'
            }
        } else {
            Write-WarnMsg '当前 PATH 未检测到 nginx 命令，已安装配置但未自动重载，请手动执行 nginx -t && nginx -s reload。'
        }
    }
}

# 启动容器
Write-Info '启动 Docker Compose...'
Push-Location $userDir
try {
    & docker compose up -d
    if ($LASTEXITCODE -ne 0) {
        Exit-WithError 'docker compose up -d 执行失败，请检查上方输出。'
    }
} finally {
    Pop-Location
}

Write-Host ''
Write-Host '============================================================' -ForegroundColor Green
Write-Host " 部署完成: $tenantName" -ForegroundColor Green
Write-Host '============================================================' -ForegroundColor Green
Write-Host " 用户目录     : $userDir"
if ($enableSsl) {
    Write-Host " 访问地址     : https://$domain"
} else {
    Write-Host " 访问地址     : http://$domain"
}
Write-Host " 反代目标     : http://127.0.0.1:$adminPort"
Write-Host " Nginx 副本   : $localNginxConf"
if ($nginxLinked) {
    Write-Host " 实体配置     : $sitesFile"
    Write-Host " 软链接位置   : $linkFile"
    Write-Host " 下线站点命令 : Remove-Item -LiteralPath '$linkFile'; nginx -s reload"
} else {
    Write-Host " 手动链接提示 : New-Item -ItemType SymbolicLink -Path '$linkFile' -Target '$sitesFile'; nginx -t; nginx -s reload"
}
if ($mode -eq 'onebot') {
    Write-Host " NapCat 密码  : $webuiToken"
    Write-Host " 查看扫码日志 : cd '$userDir'; docker compose logs -f napcat"
} else {
    Write-Host ' QQBot 提示   : 客户登录后台后在「模型与平台」填好 AppID/Secret 并切换为 qqbot 重启即可'
}
if (-not [string]::IsNullOrEmpty($expireDate)) {
    Write-Host " 到期日期     : $expireDate （已写入 $userDir\expire）"
}
Write-Host " 暂停/恢复    : cd '$userDir'; docker compose stop / start"
Write-Host '============================================================'
