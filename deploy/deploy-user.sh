#!/usr/bin/env bash
set -euo pipefail

# PlumeBot 单用户交互式部署脚本（已有 SSL + sites-available 软链接至 sites-enabled + 一户一目录一端口）
# 用法：bash deploy/deploy-user.sh
# 可选提前 export 默认值，开户时直接回车复用：
#   export NGINX_SSL_CERT=/etc/nginx/ssl/fullchain.pem
#   export NGINX_SSL_KEY=/etc/nginx/ssl/privkey.pem
#   export NGINX_SITES_DIR=/etc/nginx/sites-available
#   export NGINX_LINK_DIR=/etc/nginx/sites-enabled

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
NGINX_TPL="${SCRIPT_DIR}/nginx.conf.template"

DEFAULT_SSL_CERT="${NGINX_SSL_CERT:-/etc/nginx/ssl/fullchain.pem}"
DEFAULT_SSL_KEY="${NGINX_SSL_KEY:-/etc/nginx/ssl/privkey.pem}"
DEFAULT_SITES_DIR="${NGINX_SITES_DIR:-/etc/nginx/sites-available}"
DEFAULT_LINK_DIR="${NGINX_LINK_DIR:-/etc/nginx/sites-enabled}"

die() {
    echo "[ERROR] $*" >&2
    exit 1
}

info() {
    echo "[INFO] $*"
}

warn() {
    echo "[WARN] $*" >&2
}

require_cmd() {
    command -v "$1" >/dev/null 2>&1 || die "缺少依赖命令: $1"
}

gen_token() {
    if command -v openssl >/dev/null 2>&1; then
        openssl rand -hex 12
    else
        LC_ALL=C tr -dc 'a-f0-9' </dev/urandom | head -c 24
    fi
}

mask_secret() {
    local val="$1"
    if [[ -z "${val}" ]]; then
        echo "(未填写)"
        return 0
    fi
    local len=${#val}
    if (( len <= 6 )); then
        echo "******"
    else
        echo "${val:0:3}****${val: -3}"
    fi
}

validate_tenant_name() {
    local name="$1"
    if [[ ! "${name}" =~ ^[a-z0-9][a-z0-9-]{0,30}[a-z0-9]$ && ! "${name}" =~ ^[a-z0-9]$ ]]; then
        return 1
    fi
    return 0
}

validate_domain() {
    local dom="$1"
    if [[ ! "${dom}" =~ ^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)+$ ]]; then
        return 1
    fi
    return 0
}

validate_port() {
    local p="$1"
    if [[ ! "${p}" =~ ^[0-9]+$ ]] || (( p < 1024 || p > 65535 )); then
        return 1
    fi
    return 0
}

validate_date() {
    local d="$1"
    if [[ ! "${d}" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]]; then
        return 1
    fi
    if date -d "${d}" "+%Y-%m-%d" >/dev/null 2>&1; then
        [[ "$(date -d "${d}" "+%Y-%m-%d")" == "${d}" ]]
        return $?
    fi
    return 0
}

read_env_val() {
    local file="$1"
    local key="$2"
    [[ -f "${file}" ]] || return 0
    grep -E "^${key}=" "${file}" | head -n 1 | cut -d '=' -f 2- | tr -d '\r' || true
}

is_port_used() {
    local base_dir="$1"
    local port="$2"
    if [[ -d "${base_dir}" ]]; then
        shopt -s nullglob
        for env_file in "${base_dir}"/*/.env; do
            local k v
            for k in PLUMEBOT_ADMIN_PORT NAPCAT_WS_PORT NAPCAT_WEBUI_PORT; do
                v="$(read_env_val "${env_file}" "${k}")"
                if [[ "${v}" == "${port}" ]]; then
                    shopt -u nullglob
                    return 0
                fi
            done
        done
        shopt -u nullglob
    fi
    if command -v ss >/dev/null 2>&1; then
        if ss -ltn 2>/dev/null | grep -Eq "[:.]${port}[[:space:]]"; then
            return 0
        fi
    fi
    return 1
}

find_next_port() {
    local base_dir="$1"
    local start_port="$2"
    local p="${start_port}"
    while (( p <= 65000 )); do
        if ! is_port_used "${base_dir}" "${p}"; then
            echo "${p}"
            return 0
        fi
        p=$((p + 1))
    done
    echo "${start_port}"
}

prompt_default() {
    local label="$1"
    local default_val="$2"
    local input=""
    if [[ -n "${default_val}" ]]; then
        read -r -p "${label} [默认: ${default_val}]: " input
    else
        read -r -p "${label} (可留空回车): " input
    fi
    if [[ -z "${input}" ]]; then
        echo "${default_val}"
    else
        echo "${input}"
    fi
}

prompt_secret() {
    local label="$1"
    local default_hint="$2"
    local input=""
    if [[ -n "${default_hint}" ]]; then
        read -r -s -p "${label} [${default_hint}]: " input
    else
        read -r -s -p "${label} (输入时不回显，可留空回车): " input
    fi
    echo "" >&2
    echo "${input}"
}

escape_sed_repl() {
    printf '%s' "$1" | sed -e 's/[\\|&]/\\&/g'
}

write_env_kv() {
    local file="$1"
    local key="$2"
    local val="$3"
    val="${val//$'\r'/}"
    val="${val//$'\n'/}"
    printf '%s=%s\n' "${key}" "${val}" >> "${file}"
}

render_nginx_https_conf() {
    local tpl="$1"
    local out="$2"
    local tenant="$3"
    local dom="$4"
    local port="$5"
    local ssl_cert="$6"
    local ssl_key="$7"
    local esc_tenant esc_dom esc_port esc_cert esc_key
    esc_tenant="$(escape_sed_repl "${tenant}")"
    esc_dom="$(escape_sed_repl "${dom}")"
    esc_port="$(escape_sed_repl "${port}")"
    esc_cert="$(escape_sed_repl "${ssl_cert}")"
    esc_key="$(escape_sed_repl "${ssl_key}")"
    sed \
        -e "s|{{TENANT_NAME}}|${esc_tenant}|g" \
        -e "s|{{DOMAIN}}|${esc_dom}|g" \
        -e "s|{{ADMIN_PORT}}|${esc_port}|g" \
        -e "s|{{SSL_CERT}}|${esc_cert}|g" \
        -e "s|{{SSL_KEY}}|${esc_key}|g" \
        "${tpl}" > "${out}"
}

render_nginx_http_conf() {
    local out="$1"
    local dom="$2"
    local port="$3"
    cat > "${out}" <<EOF
server {
    listen 80;
    server_name ${dom};

    location / {
        proxy_pass http://127.0.0.1:${port};
        proxy_http_version 1.1;

        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;

        proxy_set_header Upgrade \$http_upgrade;
        proxy_set_header Connection "upgrade";

        proxy_read_timeout 120s;
        client_max_body_size 20m;
    }
}
EOF
}

write_compose_onebot() {
    local out="$1"
    cat > "${out}" <<'EOF'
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
EOF
}

write_compose_qqbot() {
    local out="$1"
    cat > "${out}" <<'EOF'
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
EOF
}

main() {
    require_cmd docker
    [[ -f "${NGINX_TPL}" ]] || die "找不到 Nginx 模板文件: ${NGINX_TPL}"

    echo "============================================================"
    echo " PlumeBot 交互式用户部署向导（Nginx SSL + 软链接 + Docker）"
    echo "============================================================"

    # 1. 用户名称
    local tenant_name=""
    while true; do
        read -r -p "1. 请输入用户名称（小写字母/数字/连字符，如 u001）: " tenant_name
        if validate_tenant_name "${tenant_name}"; then
            break
        fi
        echo "   [!] 名称非法，仅允许 1~32 位小写字母、数字和连字符，且首尾不能为连字符。"
    done

    # 2. 部署根目录
    local base_dir=""
    base_dir="$(prompt_default "2. 请输入部署根目录" "/opt/plumebot")"
    base_dir="${base_dir%/}"
    [[ -n "${base_dir}" ]] || base_dir="/opt/plumebot"
    local user_dir="${base_dir}/${tenant_name}"
    [[ ! -e "${user_dir}" ]] || die "目标用户目录已存在: ${user_dir}（为防止覆盖数据，已终止）"

    # 3. 绑定域名
    local domain=""
    while true; do
        read -r -p "3. 请输入绑定域名（如 ${tenant_name}.bot.example.com）: " domain
        if validate_domain "${domain}"; then
            break
        fi
        echo "   [!] 域名格式非法，请勿包含 http://、端口或路径。"
    done

    # 4. 运行模式
    local mode_choice=""
    local mode="onebot"
    while true; do
        echo "4. 请选择运行模式:"
        echo "   1) onebot — NapCat + PlumeBot（普通 QQ 号扫码挂机，默认）"
        echo "   2) qqbot  — 仅 PlumeBot（QQ 官方机器人 AppID/Secret，不启 NapCat）"
        read -r -p "   请输入选项 [默认: 1]: " mode_choice
        case "${mode_choice:-1}" in
            1|onebot) mode="onebot"; break ;;
            2|qqbot)  mode="qqbot"; break ;;
            *) echo "   [!] 请输入 1 或 2。" ;;
        esac
    done

    # 5. 后端管理端口 PLUMEBOT_ADMIN_PORT
    local suggested_admin_port
    suggested_admin_port="$(find_next_port "${base_dir}" 19321)"
    local admin_port=""
    while true; do
        admin_port="$(prompt_default "5. 请输入管理后台本机映射端口 (PLUMEBOT_ADMIN_PORT)" "${suggested_admin_port}")"
        if validate_port "${admin_port}" && ! is_port_used "${base_dir}" "${admin_port}"; then
            break
        fi
        echo "   [!] 端口无效或已被占用，请更换 1024~65535 内的空闲端口。"
    done

    # 6. 模式专属环境变量
    local self_id="" webui_token="" napcat_ws_port="" napcat_webui_port=""
    local qqbot_appid="" qqbot_secret=""
    if [[ "${mode}" == "onebot" ]]; then
        self_id="$(prompt_default "6a. 请输入机器人 QQ 号 (PLUMEBOT_SELFID，可留空由客户扫码登录)" "")"
        webui_token="$(prompt_secret "6b. 请输入 NapCat WebUI 密码 (WEBUI_TOKEN)" "留空自动生成随机密码")"
        if [[ -z "${webui_token}" ]]; then
            webui_token="$(gen_token)"
        fi
        local suggested_ws_port suggested_webui_port
        suggested_ws_port="$(find_next_port "${base_dir}" 13001)"
        while true; do
            napcat_ws_port="$(prompt_default "6c. 请输入 NapCat WS 端口 (NAPCAT_WS_PORT)" "${suggested_ws_port}")"
            if validate_port "${napcat_ws_port}" && [[ "${napcat_ws_port}" != "${admin_port}" ]] && ! is_port_used "${base_dir}" "${napcat_ws_port}"; then
                break
            fi
            echo "   [!] 端口无效或冲突，请更换。"
        done
        suggested_webui_port="$(find_next_port "${base_dir}" 16099)"
        while true; do
            napcat_webui_port="$(prompt_default "6d. 请输入 NapCat WebUI 端口 (NAPCAT_WEBUI_PORT)" "${suggested_webui_port}")"
            if validate_port "${napcat_webui_port}" && [[ "${napcat_webui_port}" != "${admin_port}" ]] && [[ "${napcat_webui_port}" != "${napcat_ws_port}" ]] && ! is_port_used "${base_dir}" "${napcat_webui_port}"; then
                break
            fi
            echo "   [!] 端口无效或冲突，请更换。"
        done
    else
        qqbot_appid="$(prompt_default "6a. 请输入 QQBot AppID (PLUMEBOT_QQBOT_APPID，可留空进网页填)" "")"
        qqbot_secret="$(prompt_secret "6b. 请输入 QQBot AppSecret (PLUMEBOT_QQBOT_SECRET)" "可留空进网页填")"
    fi

    # 7. 通用环境变量
    local image_name apikey_chat apikey_vision tz_val
    image_name="$(prompt_default "7a. 请输入 PlumeBot 镜像名称 (PLUMEBOT_IMAGE)" "plumebot:latest")"
    apikey_chat="$(prompt_secret "7b. 请输入对话模型 API Key (PLUMEBOT_APIKEY_CHAT)" "可留空进网页填")"
    apikey_vision="$(prompt_secret "7c. 请输入视觉模型 API Key (PLUMEBOT_APIKEY_VISION)" "可留空")"
    tz_val="$(prompt_default "7d. 请输入时区 (TZ)" "Asia/Shanghai")"

    # 8. 可选到期日期
    local expire_date=""
    while true; do
        expire_date="$(prompt_default "8. 请输入到期日期 (YYYY-MM-DD，写入 expire 文件；留空不设)" "")"
        if [[ -z "${expire_date}" ]] || validate_date "${expire_date}"; then
            break
        fi
        echo "   [!] 日期格式错误，应为 YYYY-MM-DD（例如 2027-01-16）。"
    done

    # 9. SSL 证书配置
    local enable_ssl="y"
    local ssl_cert="" ssl_key=""
    read -r -p "9. 是否启用已有 SSL 证书 (HTTPS)? [Y/n]: " enable_ssl
    if [[ -z "${enable_ssl}" || "${enable_ssl}" =~ ^[Yy]$ ]]; then
        enable_ssl="y"
        while true; do
            ssl_cert="$(prompt_default "   9a. 请输入 ssl_certificate 公钥路径" "${DEFAULT_SSL_CERT}")"
            [[ -n "${ssl_cert}" ]] && break
        done
        while true; do
            ssl_key="$(prompt_default "   9b. 请输入 ssl_certificate_key 私钥路径" "${DEFAULT_SSL_KEY}")"
            [[ -n "${ssl_key}" ]] && break
        done
        if [[ ! -f "${ssl_cert}" ]]; then
            warn "当前未找到证书文件 ${ssl_cert}（若在容器外或稍后放置可忽略）"
        fi
        if [[ ! -f "${ssl_key}" ]]; then
            warn "当前未找到私钥文件 ${ssl_key}（若在容器外或稍后放置可忽略）"
        fi
    else
        enable_ssl="n"
    fi

    # 10. 软链接部署到 Nginx sites-available -> sites-enabled
    local install_nginx="y"
    local sites_dir="${DEFAULT_SITES_DIR}"
    local link_dir="${DEFAULT_LINK_DIR}"
    local conf_filename="plumebot-${tenant_name}.conf"
    read -r -p "10. 是否写入 sites-available 并创建软链接到 sites-enabled（随后校验并重载 Nginx）? [Y/n]: " install_nginx
    if [[ -z "${install_nginx}" || "${install_nginx}" =~ ^[Yy]$ ]]; then
        install_nginx="y"
        sites_dir="$(prompt_default "    10a. 实体配置存放目录 (sites-available)" "${sites_dir}")"
        sites_dir="${sites_dir%/}"
        link_dir="$(prompt_default "    10b. 软链接目标目录 (sites-enabled / conf.d)" "${link_dir}")"
        link_dir="${link_dir%/}"
    else
        install_nginx="n"
    fi
    local sites_file="${sites_dir}/${conf_filename}"
    local link_file="${link_dir}/${conf_filename}"

    echo ""
    echo "-------------------- 部署参数确认 --------------------"
    echo " 用户名称         : ${tenant_name}"
    echo " 部署目录         : ${user_dir}"
    echo " 绑定域名         : ${domain}"
    echo " 运行模式         : ${mode}"
    echo " 镜像名称         : ${image_name}"
    echo " 管理后台映射     : 127.0.0.1:${admin_port} -> 9321"
    if [[ "${mode}" == "onebot" ]]; then
        echo " 机器人 QQ 号     : ${self_id:-(未填写)}"
        echo " NapCat WS 端口   : 127.0.0.1:${napcat_ws_port} -> 3001"
        echo " NapCat WebUI     : 127.0.0.1:${napcat_webui_port} -> 6099"
        echo " WEBUI_TOKEN      : $(mask_secret "${webui_token}")"
    else
        echo " QQBot AppID      : ${qqbot_appid:-(未填写)}"
        echo " QQBot Secret     : $(mask_secret "${qqbot_secret}")"
    fi
    echo " APIKEY_CHAT      : $(mask_secret "${apikey_chat}")"
    echo " APIKEY_VISION    : $(mask_secret "${apikey_vision}")"
    echo " 时区 (TZ)        : ${tz_val}"
    echo " 到期日期         : ${expire_date:-(不限制)}"
    if [[ "${enable_ssl}" == "y" ]]; then
        echo " HTTPS / SSL      : 启用 (${ssl_cert} / ${ssl_key})"
    else
        echo " HTTPS / SSL      : 关闭 (仅 HTTP 80)"
    fi
    if [[ "${install_nginx}" == "y" ]]; then
        echo " Nginx 实体配置   : ${sites_file}"
        echo " Nginx 软链接     : ${link_file} -> ${sites_file}"
    else
        echo " Nginx 配置输出   : ${user_dir}/nginx.conf (暂不链接)"
    fi
    echo "------------------------------------------------------"

    local confirm=""
    read -r -p "确认创建目录并启动容器吗? [Y/n]: " confirm
    if [[ -n "${confirm}" && ! "${confirm}" =~ ^[Yy]$ ]]; then
        echo "已取消部署。"
        exit 0
    fi

    # 检查镜像是否存在
    if ! docker image inspect "${image_name}" >/dev/null 2>&1; then
        warn "本机尚未发现镜像: ${image_name}"
        local build_ans=""
        read -r -p "是否立即从当前仓库 (${REPO_ROOT}) 构建 ${image_name}? [Y/n]: " build_ans
        if [[ -z "${build_ans}" || "${build_ans}" =~ ^[Yy]$ ]]; then
            info "开始构建镜像 ${image_name} ..."
            docker build -t "${image_name}" "${REPO_ROOT}"
        else
            die "缺少镜像 ${image_name}，请先构建或拉取后再运行本脚本。"
        fi
    fi

    # 创建目录
    info "创建用户目录: ${user_dir}"
    mkdir -p "${user_dir}/config" "${user_dir}/data" "${user_dir}/logs" "${user_dir}/plugins"
    if [[ "${mode}" == "onebot" ]]; then
        mkdir -p "${user_dir}/napcat/config" "${user_dir}/napcat/qq"
    fi

    # 写入 .env
    local env_file="${user_dir}/.env"
    : > "${env_file}"
    write_env_kv "${env_file}" "COMPOSE_PROJECT_NAME" "pb-${tenant_name}"
    write_env_kv "${env_file}" "TENANT_NAME" "${tenant_name}"
    write_env_kv "${env_file}" "DOMAIN" "${domain}"
    write_env_kv "${env_file}" "TENANT_MODE" "${mode}"
    write_env_kv "${env_file}" "PLUMEBOT_IMAGE" "${image_name}"
    write_env_kv "${env_file}" "TZ" "${tz_val}"
    write_env_kv "${env_file}" "PLUMEBOT_ADMIN_PORT" "${admin_port}"
    write_env_kv "${env_file}" "PLUMEBOT_APIKEY_CHAT" "${apikey_chat}"
    write_env_kv "${env_file}" "PLUMEBOT_APIKEY_VISION" "${apikey_vision}"
    if [[ "${mode}" == "onebot" ]]; then
        write_env_kv "${env_file}" "PLUMEBOT_ONEBOT_WS_URL" "ws://napcat:3001"
        write_env_kv "${env_file}" "PLUMEBOT_SELFID" "${self_id}"
        write_env_kv "${env_file}" "WEBUI_TOKEN" "${webui_token}"
        write_env_kv "${env_file}" "NAPCAT_WS_PORT" "${napcat_ws_port}"
        write_env_kv "${env_file}" "NAPCAT_WEBUI_PORT" "${napcat_webui_port}"
    else
        write_env_kv "${env_file}" "PLUMEBOT_QQBOT_APPID" "${qqbot_appid}"
        write_env_kv "${env_file}" "PLUMEBOT_QQBOT_SECRET" "${qqbot_secret}"
    fi
    chmod 600 "${env_file}" || true

    # 写入 docker-compose.yml
    local compose_file="${user_dir}/docker-compose.yml"
    if [[ "${mode}" == "onebot" ]]; then
        write_compose_onebot "${compose_file}"
    else
        write_compose_qqbot "${compose_file}"
    fi

    # 写入 expire 文件
    if [[ -n "${expire_date}" ]]; then
        printf '%s\n' "${expire_date}" > "${user_dir}/expire"
    fi

    # 渲染 Nginx 配置
    local local_nginx_conf="${user_dir}/nginx.conf"
    if [[ "${enable_ssl}" == "y" ]]; then
        render_nginx_https_conf "${NGINX_TPL}" "${local_nginx_conf}" "${tenant_name}" "${domain}" "${admin_port}" "${ssl_cert}" "${ssl_key}"
    else
        render_nginx_http_conf "${local_nginx_conf}" "${domain}" "${admin_port}"
    fi

    # 安装 sites 文件 + 软链接到 conf.d（带失败自动回滚）
    if [[ "${install_nginx}" == "y" ]]; then
        info "写入 Nginx 实体配置: ${sites_file}"
        mkdir -p "${sites_dir}" "${link_dir}"
        cp "${local_nginx_conf}" "${sites_file}"
        info "创建软链接: ${link_file} -> ${sites_file}"
        ln -sfn "${sites_file}" "${link_file}"
        if command -v nginx >/dev/null 2>&1; then
            info "校验 Nginx 配置..."
            if ! nginx -t; then
                warn "nginx -t 校验失败！正在回滚删除软链接 ${link_file}，保护线上站点不受影响..."
                rm -f "${link_file}"
                die "Nginx 配置校验未通过，请检查证书路径或 ${sites_file} 后重试"
            fi
            info "重载 Nginx..."
            nginx -s reload
        else
            warn "未检测到 nginx 命令，已创建软链接但未自动重载，请手动执行 nginx -t && nginx -s reload。"
        fi
    fi

    # 启动容器
    info "启动 Docker Compose..."
    (cd "${user_dir}" && docker compose up -d)

    echo ""
    echo "============================================================"
    echo " 部署完成: ${tenant_name}"
    echo "============================================================"
    echo " 用户目录     : ${user_dir}"
    if [[ "${enable_ssl}" == "y" ]]; then
        echo " 访问地址     : https://${domain}"
    else
        echo " 访问地址     : http://${domain}"
    fi
    echo " 反代目标     : http://127.0.0.1:${admin_port}"
    echo " Nginx 副本   : ${local_nginx_conf}"
    if [[ "${install_nginx}" == "y" ]]; then
        echo " 实体配置     : ${sites_file}"
        echo " 软链接位置   : ${link_file}"
        echo " 下线站点命令 : rm -f ${link_file} && nginx -s reload"
    else
        echo " 手动软链命令 : cp ${local_nginx_conf} ${sites_file} && ln -sfn ${sites_file} ${link_file} && nginx -t && nginx -s reload"
    fi
    if [[ "${mode}" == "onebot" ]]; then
        echo " NapCat 密码  : ${webui_token}"
        echo " 查看扫码日志 : cd ${user_dir} && docker compose logs -f napcat"
    else
        echo " QQBot 提示   : 客户登录后台后在「模型与平台」填好 AppID/Secret 并切换为 qqbot 重启即可"
    fi
    if [[ -n "${expire_date}" ]]; then
        echo " 到期日期     : ${expire_date}（已写入 ${user_dir}/expire）"
    fi
    echo " 暂停/恢复    : cd ${user_dir} && docker compose stop / start"
    echo "============================================================"
}

main "$@"
