// Package config 负责加载和解析 config.yaml 配置文件。
package config

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/viper"

	"plumebot/pkg/logger"
)

//go:embed config.default.yaml
var defaultConfigYAML []byte

const (
	EnvSelfID            = "PLUMEBOT_SELFID"
	EnvQQBotAppID        = "PLUMEBOT_QQBOT_APPID"
	EnvQQBotSecret       = "PLUMEBOT_QQBOT_SECRET"
	EnvAdminHost         = "PLUMEBOT_ADMIN_HOST"
	EnvOneBotWsURL       = "PLUMEBOT_ONEBOT_WS_URL"
	EnvUpdateEnabled     = "PLUMEBOT_UPDATE_ENABLED"
	EnvModelAPIKeyPrefix = "PLUMEBOT_APIKEY_"
	EnvSelfIDPrefix      = "PLUMEBOT_SELFID_"
	EnvOneBotWsURLPrefix = "PLUMEBOT_ONEBOT_WS_URL_"
	EnvOneBotTokenPrefix = "PLUMEBOT_ONEBOT_TOKEN_"
	EnvQQBotAppIDPrefix  = "PLUMEBOT_QQBOT_APPID_"
	EnvQQBotSecretPrefix = "PLUMEBOT_QQBOT_SECRET_"
)

// SanitizedEnvSuffix 将配置名称归一化为仅含 [A-Z0-9_] 的大写环境变量后缀。
func SanitizedEnvSuffix(name string) string {
	upper := strings.ToUpper(strings.TrimSpace(name))
	if upper == "" {
		return ""
	}
	var sb strings.Builder
	sb.Grow(len(upper))
	for _, r := range upper {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('_')
		}
	}
	return sb.String()
}

// LookupPlatformConfigEnv 按配置名精确/归一化查找环境变量，仅在匹配默认配置名时回退到旧全局环境变量。
func LookupPlatformConfigEnv(prefix, configName, legacyEnv, legacyDefaultName string, lookup func(string) string) (val string, envVar string) {
	trimmed := strings.TrimSpace(configName)
	if trimmed == "" {
		return "", ""
	}
	if lookup == nil {
		lookup = os.Getenv
	}
	upper := strings.ToUpper(trimmed)
	exact := prefix + upper
	if v := strings.TrimSpace(lookup(exact)); v != "" {
		return v, exact
	}
	sanitizedSuffix := SanitizedEnvSuffix(trimmed)
	if sanitizedSuffix != "" {
		sanitized := prefix + sanitizedSuffix
		if sanitized != exact {
			if v := strings.TrimSpace(lookup(sanitized)); v != "" {
				return v, sanitized
			}
		}
	}
	if legacyEnv != "" && trimmed == legacyDefaultName {
		if v := strings.TrimSpace(lookup(legacyEnv)); v != "" {
			return v, legacyEnv
		}
	}
	return "", ""
}

// ModelAPIKeyEnvVar 返回指定模型条目的 api_key 环境变量名。
func ModelAPIKeyEnvVar(name string) string {
	return EnvModelAPIKeyPrefix + strings.ToUpper(name)
}

// SanitizedModelAPIKeyEnvVar 返回非 [A-Z0-9_] 字符归一化为下划线后的模型环境变量名。
func SanitizedModelAPIKeyEnvVar(name string) string {
	upper := strings.ToUpper(strings.TrimSpace(name))
	if upper == "" {
		return ""
	}
	var sb strings.Builder
	sb.Grow(len(EnvModelAPIKeyPrefix) + len(upper))
	sb.WriteString(EnvModelAPIKeyPrefix)
	for _, r := range upper {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('_')
		}
	}
	return sb.String()
}

// LookupModelAPIKeyEnv 按精确名优先、归一化名回退的顺序查找模型 api_key 环境变量。
func LookupModelAPIKeyEnv(name string, lookup func(string) string) (val string, envVar string) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", ""
	}
	if lookup == nil {
		lookup = os.Getenv
	}
	exact := ModelAPIKeyEnvVar(trimmed)
	if v := lookup(exact); v != "" {
		return v, exact
	}
	sanitized := SanitizedModelAPIKeyEnvVar(trimmed)
	if sanitized != "" && sanitized != exact {
		if v := lookup(sanitized); v != "" {
			return v, sanitized
		}
	}
	return "", ""
}

const (
	DefaultBotName     = "PlumeBot"
	DefaultBotPlatform = "onebot"
	DefaultWsURL       = "ws://127.0.0.1:3001"

	DefaultAgentName        = "PlumeBot"
	DefaultAgentDescription = "PlumeBot：多平台智能群组交互与管理助手。"
	DefaultSystemPrompt     = "你是智能群组助手 PlumeBot，负责解答群成员提问并协助日常群务管理，回复简洁自然。"

	DefaultLLMProvider       = "openai"
	DefaultOpenAIBaseURL     = "https://api.openai.com/v1"
	DefaultLLMTimeoutSeconds = 60 // 秒

	DefaultEnergyMax         = 100
	DefaultEnergyCost        = 10
	DefaultEnergyRecover     = 5 // 点/分钟
	DefaultEnergyThreshold   = 20
	DefaultCooldownSeconds   = 60 // 秒
	DefaultConsecutiveLimit  = 5
	DefaultRestSeconds       = 300 // 秒
	DefaultQuietHoursStart   = "23:00"
	DefaultQuietHoursEnd     = "07:00"
	DefaultShortMessageChars = 4

	DefaultFactsPerMember       = 3
	DefaultJargonCap            = 20
	DefaultDescribeRecentRounds = 5
	DefaultDescribePerTurnCap   = 10

	DefaultAdminHost            = "127.0.0.1"
	DefaultAdminPort            = 9321
	MaxAdminPort                = 10024
	DefaultAdminTokenTTLSeconds = 86400 // 秒
	DefaultAdminWebDir          = "web"

	DefaultUpdateEnabled     = true
	DefaultUpdateRepo        = "plumebot/plumeBot"
	DefaultUpdateProxyPrefix = "https://gh-proxy.com/"

	UpdatePendingFile = ".update_pending"
)

// Config 是应用程序的根配置结构体。
type Config struct {
	Bot        BotConfig        `mapstructure:"bot"`
	Onebot     OnebotConfig     `mapstructure:"onebot"`
	QQBot      QQBotConfig      `mapstructure:"qqbot"`
	Log        LogConfig        `mapstructure:"log"`
	Control    ControlConfig    `mapstructure:"control"`
	Middleware MiddlewareConfig `mapstructure:"middleware"`
	LLM        LLMConfig        `mapstructure:"llm"`
	Tools      ToolsConfig      `mapstructure:"tools"`
	Agent      AgentConfig      `mapstructure:"agent"`
	Admin      AdminConfig      `mapstructure:"admin"`
	Update     UpdateConfig     `mapstructure:"update"`

	raw *Config `mapstructure:"-"`
}

// BotConfig 定义机器人基础标识与默认平台。
type BotConfig struct {
	Name     string `mapstructure:"name"`
	SelfID   string `mapstructure:"self_id"`
	Platform string `mapstructure:"platform"`
}

// OnebotConfig 定义 OneBot 正向 WebSocket 连接参数。
type OnebotConfig struct {
	WsURL       string `mapstructure:"ws_url"`
	AccessToken string `mapstructure:"access_token"`
}

// QQBotConfig 定义腾讯 QQ 官方机器人凭证与环境配置。
type QQBotConfig struct {
	AppID        string `mapstructure:"app_id"`
	ClientSecret string `mapstructure:"client_secret"`
	Sandbox      bool   `mapstructure:"sandbox"`
}

// LogConfig 定义日志级别配置。
type LogConfig struct {
	Level string `mapstructure:"level"`
}

// ControlConfig 定义消息触发模式与状态规则默认值。
type ControlConfig struct {
	Mode  string             `mapstructure:"mode"`
	State ControlStateConfig `mapstructure:"state"`
}

// ControlStateConfig 定义触发控制状态规则的全局默认参数。
type ControlStateConfig struct {
	EnergyMax         int    `mapstructure:"energy_max"`
	EnergyCost        int    `mapstructure:"energy_cost"`
	EnergyRecover     int    `mapstructure:"energy_recover"` // 点/分钟
	EnergyThreshold   int    `mapstructure:"energy_threshold"`
	CooldownSeconds   int    `mapstructure:"cooldown_seconds"` // 秒
	ConsecutiveLimit  int    `mapstructure:"consecutive_limit"`
	RestSeconds       int    `mapstructure:"rest_seconds"` // 秒
	QuietHoursStart   string `mapstructure:"quiet_hours_start"`
	QuietHoursEnd     string `mapstructure:"quiet_hours_end"`
	ShortMessageChars int    `mapstructure:"short_message_chars"`
}

// MiddlewareConfig 定义消息管线限流与敏感词过滤配置。
type MiddlewareConfig struct {
	RateLimit      RateLimitConfig `mapstructure:"rate_limit"`
	SensitiveWords []string        `mapstructure:"sensitive_words"`
}

// RateLimitConfig 定义令牌桶限流参数。
type RateLimitConfig struct {
	Rate           float64 `mapstructure:"rate"` // 个/秒
	Burst          int     `mapstructure:"burst"`
	MaxWaitSeconds int     `mapstructure:"max_wait_seconds"` // 秒
}

// LLMConfig 定义模型池、角色路由与提示词组装参数。
type LLMConfig struct {
	TimeoutSeconds      int              `mapstructure:"timeout_seconds"` // 秒
	NativeMultimodal    bool             `mapstructure:"native_multimodal"`
	Models              []LLMModelConfig `mapstructure:"models"`
	ChatModel           string           `mapstructure:"chat_model"`
	VisionModel         string           `mapstructure:"vision_model"`
	EmbeddingModel      string           `mapstructure:"embedding_model"`
	RecallMinSimilarity *float64         `mapstructure:"recall_min_similarity"`
	Prompt              PromptConfig     `mapstructure:"prompt"`
}

// PromptConfig 定义上下文组装时的事实、黑话与图片描述上限。
type PromptConfig struct {
	FactsPerMember       int `mapstructure:"facts_per_member"`
	JargonCap            int `mapstructure:"jargon_cap"`
	DescribeRecentRounds int `mapstructure:"describe_recent_rounds"`
	DescribePerTurnCap   int `mapstructure:"describe_per_turn_cap"`
}

// LLMModelConfig 定义单个模型条目的端点与采样参数。
type LLMModelConfig struct {
	Name        string   `mapstructure:"name"`
	Provider    string   `mapstructure:"provider"`
	BaseURL     string   `mapstructure:"base_url"`
	APIKey      string   `mapstructure:"api_key"`
	Model       string   `mapstructure:"model"`
	Temperature *float64 `mapstructure:"temperature"`
	MaxTokens   int      `mapstructure:"max_tokens"`
}

// ByName 按名称查找模型条目，名称为空时返回首个条目。
func (c LLMConfig) ByName(name string) (LLMModelConfig, bool) {
	if name == "" {
		if len(c.Models) == 0 {
			return LLMModelConfig{}, false
		}
		return c.Models[0], true
	}
	for _, m := range c.Models {
		if m.Name == name {
			return m, true
		}
	}
	return LLMModelConfig{}, false
}

// ChatEntry 返回对话模型条目。
func (c LLMConfig) ChatEntry() (LLMModelConfig, bool) {
	return c.ByName(c.ChatModel)
}

// VisionEntry 返回视觉模型条目，未配置时返回 false。
func (c LLMConfig) VisionEntry() (LLMModelConfig, bool) {
	if c.VisionModel == "" {
		return LLMModelConfig{}, false
	}
	return c.ByName(c.VisionModel)
}

// EmbeddingEntry 返回向量模型条目，未配置时返回 false。
func (c LLMConfig) EmbeddingEntry() (LLMModelConfig, bool) {
	if c.EmbeddingModel == "" {
		return LLMModelConfig{}, false
	}
	return c.ByName(c.EmbeddingModel)
}

// ToolsConfig 定义启用的工具列表与输出截断上限。
type ToolsConfig struct {
	Enabled             []string `mapstructure:"enabled"`
	MaxOutputChars      int      `mapstructure:"max_output_chars"`
	MaxTotalOutputChars int      `mapstructure:"max_total_output_chars"`
}

// AgentConfig 定义默认智能体的元数据与系统提示词。
type AgentConfig struct {
	Name         string `mapstructure:"name"`
	Description  string `mapstructure:"description"`
	SystemPrompt string `mapstructure:"system_prompt"`
}

// AdminConfig 定义管理控制台服务地址、端口、鉴权与静态目录配置。
type AdminConfig struct {
	Enabled         bool   `mapstructure:"enabled"`
	Host            string `mapstructure:"host"`
	Port            int    `mapstructure:"port"`
	JWTSecret       string `mapstructure:"jwt_secret"`
	TokenTTLSeconds int    `mapstructure:"token_ttl_seconds"` // 秒
	WebDir          string `mapstructure:"web_dir"`
}

// UpdateConfig 定义在线自动更新仓库、代理与镜像配置。
type UpdateConfig struct {
	Enabled         *bool    `mapstructure:"enabled"`
	Repo            string   `mapstructure:"repo"`
	ProxyURL        string   `mapstructure:"proxy_url"`
	Mirrors         []string `mapstructure:"mirrors"`
	AllowPrerelease bool     `mapstructure:"allow_prerelease"`
}

// IsEnabled 返回在线更新是否启用。
func (c UpdateConfig) IsEnabled() bool {
	if c.Enabled == nil {
		return DefaultUpdateEnabled
	}
	return *c.Enabled
}

// Load 加载 YAML 配置文件，缺失时写入内置默认模板，并应用敏感字段的环境变量覆盖。
func Load(path string) (*Config, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err := writeDefault(path); err != nil {
			return nil, err
		}
		logger.Info("配置文件不存在，已写入默认模板（请按需修改）", logger.S("path", path))
	}

	v := viper.New()
	v.SetConfigFile(path)
	if err := v.ReadInConfig(); err != nil {
		return nil, err
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, err
	}

	rawSnap := cloneConfig(cfg)
	cfg.raw = &rawSnap
	applyEnvOverrides(&cfg, true)

	logger.Info("配置加载完成", logger.S("path", path))
	return &cfg, nil
}

// RawWithoutEnv 返回未叠加环境变量的原始文件配置快照。
func (c Config) RawWithoutEnv() Config {
	if c.raw != nil {
		return cloneConfig(*c.raw)
	}
	return cloneConfig(c)
}

func cloneConfig(c Config) Config {
	cp := c
	cp.raw = nil
	if c.Middleware.SensitiveWords != nil {
		cp.Middleware.SensitiveWords = append([]string(nil), c.Middleware.SensitiveWords...)
	}
	if c.LLM.RecallMinSimilarity != nil {
		v := *c.LLM.RecallMinSimilarity
		cp.LLM.RecallMinSimilarity = &v
	}
	if c.LLM.Models != nil {
		cp.LLM.Models = make([]LLMModelConfig, len(c.LLM.Models))
		for i, m := range c.LLM.Models {
			if m.Temperature != nil {
				t := *m.Temperature
				m.Temperature = &t
			}
			cp.LLM.Models[i] = m
		}
	}
	if c.Tools.Enabled != nil {
		cp.Tools.Enabled = append([]string(nil), c.Tools.Enabled...)
	}
	if c.Update.Enabled != nil {
		v := *c.Update.Enabled
		cp.Update.Enabled = &v
	}
	if c.Update.Mirrors != nil {
		cp.Update.Mirrors = append([]string(nil), c.Update.Mirrors...)
	}
	return cp
}

func applyEnvOverrides(cfg *Config, logChanges bool) {
	for i := range cfg.LLM.Models {
		m := &cfg.LLM.Models[i]
		if key, envName := LookupModelAPIKeyEnv(m.Name, os.Getenv); key != "" {
			m.APIKey = key
			if logChanges {
				logger.Info("api_key 已被环境变量覆盖", logger.S("env", envName),
					logger.S("model", m.Name))
			}
		}
	}
	if selfID := os.Getenv(EnvSelfID); selfID != "" {
		cfg.Bot.SelfID = selfID
		if logChanges {
			logger.Info("bot.self_id 已被环境变量覆盖", logger.S("env", EnvSelfID))
		}
	}
	if appID := os.Getenv(EnvQQBotAppID); appID != "" {
		cfg.QQBot.AppID = appID
		if logChanges {
			logger.Info("qqbot.app_id 已被环境变量覆盖", logger.S("env", EnvQQBotAppID))
		}
	}
	if secret := os.Getenv(EnvQQBotSecret); secret != "" {
		cfg.QQBot.ClientSecret = secret
		if logChanges {
			logger.Info("qqbot.client_secret 已被环境变量覆盖", logger.S("env", EnvQQBotSecret))
		}
	}
	if adminHost := strings.TrimSpace(os.Getenv(EnvAdminHost)); adminHost != "" {
		cfg.Admin.Host = adminHost
		if logChanges {
			logger.Info("admin.host 已被环境变量覆盖", logger.S("env", EnvAdminHost), logger.S("host", adminHost))
		}
	}
	if wsURL := strings.TrimSpace(os.Getenv(EnvOneBotWsURL)); wsURL != "" {
		cfg.Onebot.WsURL = wsURL
		if logChanges {
			logger.Info("onebot.ws_url 已被环境变量覆盖", logger.S("env", EnvOneBotWsURL), logger.S("ws_url", wsURL))
		}
	}
	if rawUpdate := strings.TrimSpace(os.Getenv(EnvUpdateEnabled)); rawUpdate != "" {
		if parsed, err := strconv.ParseBool(rawUpdate); err == nil {
			cfg.Update.Enabled = &parsed
			if logChanges {
				logger.Info("update.enabled 已被环境变量覆盖", logger.S("env", EnvUpdateEnabled), logger.B("enabled", parsed))
			}
		} else if logChanges {
			logger.Warn("环境变量 update.enabled 解析失败，已忽略", logger.S("env", EnvUpdateEnabled), logger.S("value", rawUpdate))
		}
	}
}

func writeDefault(path string) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("创建配置目录失败: %w", err)
		}
	}
	if err := os.WriteFile(path, defaultConfigYAML, 0o644); err != nil {
		return fmt.Errorf("写入默认配置文件 %s 失败: %w", path, err)
	}
	return nil
}
