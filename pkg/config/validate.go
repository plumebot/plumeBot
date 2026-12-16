package config

import (
	"bytes"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Validate 校验配置项的合法性与必要约束。
func Validate(cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("配置不能为空")
	}

	if len(cfg.LLM.Models) > 0 {
		chat, ok := cfg.LLM.ChatEntry()
		if !ok {
			return fmt.Errorf("llm.chat_model(%q) 未命中任何模型条目", cfg.LLM.ChatModel)
		}
		if strings.TrimSpace(chat.Model) == "" {
			return fmt.Errorf("对话模型条目 %q 的 model 字段不能为空", chat.Name)
		}
	}

	switch cfg.Bot.Platform {
	case "", "onebot", "qqbot":
	default:
		return fmt.Errorf("bot.platform 非法 %q（仅允许 onebot 或 qqbot）", cfg.Bot.Platform)
	}

	if ws := strings.TrimSpace(cfg.Onebot.WsURL); ws != "" {
		u, err := url.Parse(ws)
		if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" {
			return fmt.Errorf("onebot.ws_url 非法 %q（需为 ws:// 或 wss:// 地址）", cfg.Onebot.WsURL)
		}
	}

	switch cfg.Log.Level {
	case "", "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("log.level 非法 %q（仅允许 debug/info/warn/error）", cfg.Log.Level)
	}

	if cfg.Control.Mode != "" && cfg.Control.Mode != "mention" && cfg.Control.Mode != "auto" {
		return fmt.Errorf("control.mode 非法 %q（仅允许 mention 或 auto）", cfg.Control.Mode)
	}

	if err := validateHHMM("control.state.quiet_hours_start", cfg.Control.State.QuietHoursStart); err != nil {
		return err
	}
	if err := validateHHMM("control.state.quiet_hours_end", cfg.Control.State.QuietHoursEnd); err != nil {
		return err
	}

	if err := validateAdminHost(cfg.Admin.Host); err != nil {
		return err
	}
	if cfg.Admin.Port > MaxAdminPort {
		return fmt.Errorf("admin.port(%d) 不能大于上限 %d", cfg.Admin.Port, MaxAdminPort)
	}
	if err := validateAdminWebDir(cfg.Admin.WebDir); err != nil {
		return err
	}

	if err := validateUpdateRepo(cfg.Update.Repo); err != nil {
		return err
	}
	if err := validateProxyURL(cfg.Update.ProxyURL); err != nil {
		return err
	}
	for i, mirror := range cfg.Update.Mirrors {
		if err := validateMirrorURL(i, mirror); err != nil {
			return err
		}
	}

	return nil
}

// CheckFile 只读校验指定路径的配置文件，不写入磁盘。
func CheckFile(path string) error {
	return checkConfigWithRequiredKeys(path, requiredAfterUpdateKeys)
}

func checkConfigWithRequiredKeys(path string, requiredKeys [][]string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s 是目录而非配置文件", path)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	effectiveRaw, _, err := simulateRequiredKeysAST(raw, requiredKeys)
	if err != nil {
		return err
	}

	v := viper.New()
	v.SetConfigType("yaml")
	if err := v.ReadConfig(bytes.NewReader(effectiveRaw)); err != nil {
		return fmt.Errorf("配置读取失败: %w", err)
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return fmt.Errorf("配置字段类型错误: %w", err)
	}

	applyEnvOverrides(&cfg, false)
	return Validate(&cfg)
}

func validateAdminHost(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if net.ParseIP(trimmed) != nil {
		return nil
	}
	if strings.ContainsAny(trimmed, " \t\r\n/:") {
		return fmt.Errorf("admin.host 非法 %q（需为纯 IP 地址，如 127.0.0.1 或 0.0.0.0，不要包含端口或协议）", raw)
	}
	return fmt.Errorf("admin.host 非法 %q（需为合法 IP 地址，如 127.0.0.1 或 0.0.0.0）", raw)
}

func validateHHMM(field, val string) error {
	if val == "" {
		return nil
	}
	if len(val) != 5 || val[2] != ':' {
		return fmt.Errorf("%s 非法 %q（需为 HH:MM 格式，如 23:00）", field, val)
	}
	if _, err := time.Parse("15:04", val); err != nil {
		return fmt.Errorf("%s 非法 %q（需为 HH:MM 格式，如 23:00）", field, val)
	}
	return nil
}

func validateUpdateRepo(repo string) error {
	if repo == "" {
		return nil
	}
	if strings.Contains(repo, "://") || strings.ContainsAny(repo, " \t\r\n") {
		return fmt.Errorf("update.repo 非法 %q（需为 owner/repo 格式）", repo)
	}
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return fmt.Errorf("update.repo 非法 %q（需为 owner/repo 格式）", repo)
	}
	return nil
}

func validateProxyURL(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("update.proxy_url 非法 %q", raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return nil
	default:
		return fmt.Errorf("update.proxy_url 协议不支持 %q（仅支持 http/https/socks5/socks5h）", u.Scheme)
	}
}

func validateMirrorURL(idx int, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("update.mirrors[%d] 不能为空", idx)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("update.mirrors[%d] 非法 %q", idx, raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return nil
	default:
		return fmt.Errorf("update.mirrors[%d] 协议不支持 %q（仅支持 http/https）", idx, u.Scheme)
	}
}

// validateAdminWebDir 防止前端目录覆盖工作目录、配置、数据或插件目录。
func validateAdminWebDir(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	cleaned := filepath.Clean(trimmed)
	if cleaned == "." || cleaned == ".." {
		return fmt.Errorf("admin.web_dir 不能为相对基准目录 %q", raw)
	}
	absWeb, err := filepath.Abs(cleaned)
	if err != nil {
		return fmt.Errorf("admin.web_dir 路径无效 %q: %w", raw, err)
	}
	if filepath.Dir(absWeb) == absWeb {
		return fmt.Errorf("admin.web_dir 不能为根目录 %q", raw)
	}
	if absCWD, err := filepath.Abs("."); err == nil && isSameOrParentPath(absWeb, absCWD) {
		return fmt.Errorf("admin.web_dir(%q) 不能指向工作目录或其父目录", raw)
	}
	if absCfg, err := filepath.Abs("config.yaml"); err == nil && isSameOrParentPath(absWeb, absCfg) {
		return fmt.Errorf("admin.web_dir(%q) 不能包含配置文件 config.yaml", raw)
	}
	if absData, err := filepath.Abs("data"); err == nil && pathsOverlap(absWeb, absData) {
		return fmt.Errorf("admin.web_dir(%q) 不能与数据目录 data 重叠", raw)
	}
	if absPlugins, err := filepath.Abs("plugins"); err == nil && pathsOverlap(absWeb, absPlugins) {
		return fmt.Errorf("admin.web_dir(%q) 不能与插件目录 plugins 重叠", raw)
	}
	return nil
}

func isSameOrParentPath(parent, target string) bool {
	p := filepath.Clean(parent)
	t := filepath.Clean(target)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
		t = strings.ToLower(t)
	}
	rel, err := filepath.Rel(p, t)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func pathsOverlap(a, b string) bool {
	return isSameOrParentPath(a, b) || isSameOrParentPath(b, a)
}
