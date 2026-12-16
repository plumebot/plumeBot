# Docker 部署与 Nginx 域名接入指南

本文介绍如何使用根目录的 [Dockerfile](../../Dockerfile)、[docker-compose.yml](../../docker-compose.yml) 与 [.env.example](../../.env.example) 在服务器上运行 PlumeBot，并通过宿主机 Nginx 将不同客户的域名反向代理到各自的容器端口。

---

## 1. 构建镜像

在服务器代码目录执行：

```bash
docker build -t plumebot:latest .
```

如果服务器位于国内网络环境，可传入加速构建参数：

```bash
docker build \
  --build-arg GOPROXY=https://goproxy.cn,direct \
  --build-arg NPM_REGISTRY=https://registry.npmmirror.com \
  -t plumebot:latest .
```

---

## 2. 单实例启动

```bash
cp .env.example .env
# 按需编辑 .env：填入 PLUMEBOT_SELFID、WEBUI_TOKEN、PLUMEBOT_APIKEY_CHAT 等

# OneBot (NapCat + PlumeBot) 模式：
docker compose up -d
docker compose logs -f napcat   # 查看首次登录二维码并用手机 QQ 扫码

# 仅使用 QQ 官方机器人（qqbot）时，只启动 plumebot 即可：
docker compose up -d --no-deps plumebot
```

默认所有端口均绑定在宿主机 `127.0.0.1`（`9321` 管理台、`3001` WS、`6099` NapCat WebUI），不会直接暴露到公网。

---

## 3. 多客户部署（一客户一目录一端口）

### 方式 A：运行交互式自动部署脚本（推荐）

直接运行仓库提供的交互式向导脚本，按提示输入用户名称、绑定域名、端口、已有 SSL 证书路径及各项环境变量，脚本会自动创建目录、生成 `.env` / `docker-compose.yml`、基于 [deploy/nginx.conf.template](../../deploy/nginx.conf.template) 渲染含 HTTPS 的 Nginx 配置、写入 `sites-available` 并软链接到 `sites-enabled`（校验 `nginx -t` 失败自动回滚）最后启动容器：

```bash
# Linux：
# 可选提前把你服务器固定的 SSL 泛域名证书和 Nginx 目录设为默认值，开户时一路回车即可
export NGINX_SSL_CERT=/etc/nginx/ssl/fullchain.pem
export NGINX_SSL_KEY=/etc/nginx/ssl/privkey.pem
export NGINX_SITES_DIR=/etc/nginx/sites-available
export NGINX_LINK_DIR=/etc/nginx/sites-enabled

bash deploy/deploy-user.sh
```

```powershell
# Windows PowerShell（建议管理员终端以支持创建 Nginx 符号链接）：
powershell -ExecutionPolicy Bypass -File deploy\deploy-user.ps1
```

> 以后如需临时下线某个客户站点，直接删除对应的软链接并重载 Nginx 即可（保留实体配置）：
> `rm -f /etc/nginx/sites-enabled/plumebot-u001.conf && nginx -s reload`

### 方式 B：手动创建目录与配置

如需手动管理，每卖出一名客户为其新建一个独立目录（例如 `/opt/plumebot/u001`、`/opt/plumebot/u002`），放入根目录的 `docker-compose.yml` 与独立的 `.env` 即可完全隔离数据与运行态。

### 3.1 客户 `.env` 关键差异配置

以客户 `u001`（分配本机管理端口 `19321`）为例，在 `/opt/plumebot/u001/.env` 中设置：

```dotenv
COMPOSE_PROJECT_NAME=pb-u001
PLUMEBOT_IMAGE=plumebot:latest

# 客户管理台监听在宿主机回环的独立端口（供 Nginx 反代）
PLUMEBOT_ADMIN_BIND=127.0.0.1
PLUMEBOT_ADMIN_PORT=19321

# 若该客户使用 OneBot（同时启动 napcat），需确保宿主机端口不与其他客户冲突：
NAPCAT_WS_PORT=13001
NAPCAT_WEBUI_PORT=16099
PLUMEBOT_SELFID=
WEBUI_TOKEN=请改为强随机密码
```

> **提示**：容器内的 `plumebot` 通过 Docker 内网 `ws://napcat:3001` 连接自己的 `napcat`，不依赖宿主机 `NAPCAT_WS_PORT`；因此如不需要从宿主机连接 NapCat，也可直接删掉 `docker-compose.yml` 中 `napcat` 的 `ports` 段。

在对应客户目录下启动容器：

```bash
# OneBot 客户：
cd /opt/plumebot/u001 && docker compose up -d

# QQBot 官方机器人客户（不启 napcat）：
cd /opt/plumebot/u002 && docker compose up -d --no-deps plumebot
```

---

## 4. Nginx 域名反向代理与 HTTPS

1. **域名解析**：建议在 DNS 控制台添加一条泛解析 `A` 记录 `*.bot.你的域名.com` → `你的服务器公网 IP`（或让客户将独立域名 `A`/`CNAME` 解析到你的服务器）。
2. **Nginx 站点配置**（以 `/etc/nginx/conf.d/plumebot-u001.conf` 为例，反代到 `127.0.0.1:19321`）：

```nginx
server {
    listen 80;
    server_name u001.bot.example.com;

    location / {
        proxy_pass http://127.0.0.1:19321;
        proxy_http_version 1.1;

        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";

        proxy_read_timeout 120s;
        client_max_body_size 20m;
    }
}
```

3. **校验重载并签发 HTTPS 证书**：

```bash
sudo nginx -t && sudo nginx -s reload
sudo certbot --nginx -d u001.bot.example.com
```

---

## 5. 客户首次交付清单

1. 将专属地址 `https://u001.bot.example.com` 发给客户，提醒**首次访问时第一时间注册唯一管理员账号**（首账号创建后注册入口自动关闭）。
2. 客户登录后在「模型与平台」填写 LLM API Key：
   - **OneBot 客户**：在客户目录执行 `docker compose logs -f napcat` 获取登录二维码发给客户手机 QQ 扫码。
   - **QQBot 客户**：在管理台填入 `AppID` 与 `ClientSecret`，切换平台为 `qqbot` 后点击顶部横幅的「立即优雅重启」。
