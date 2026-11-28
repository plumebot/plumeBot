package config

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Validate 校验无法由消费包通过默认值安全兜底的硬配置约束。
func Validate(cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("配置不能为空")
	}

	chat, ok := cfg.LLM.ChatEntry()
	if !ok {
		if len(cfg.LLM.Models) == 0 {
			return fmt.Errorf("llm.models 不能为空")
		}
		return fmt.Errorf("llm.chat_model(%q) 未命中任何模型条目", cfg.LLM.ChatModel)
	}
	if strings.TrimSpace(chat.Model) == "" {
		return fmt.Errorf("对话模型条目 %q 的 model 字段不能为空", chat.Name)
	}

	switch cfg.Bot.Platform {
	case "", "onebot":
	case "qqbot":
		if strings.TrimSpace(cfg.QQBot.AppID) == "" {
			return fmt.Errorf("bot.platform 为 qqbot 时 qqbot.app_id 不能为空（可配置 qqbot.app_id 或环境变量 %s）", EnvQQBotAppID)
		}
		if strings.TrimSpace(cfg.QQBot.ClientSecret) == "" {
			return fmt.Errorf("bot.platform 为 qqbot 时 qqbot.client_secret 不能为空（可配置 qqbot.client_secret 或环境变量 %s）", EnvQQBotSecret)
		}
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

// CheckFile 以纯只读方式校验指定路径的配置文件：
// 在内存中模拟缺失必要键补全后再校验，绝不创建缺失文件、绝不写回磁盘、不依赖日志初始化。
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
