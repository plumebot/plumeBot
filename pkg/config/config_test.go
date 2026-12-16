package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// 配置文件不存在时：写入嵌入的默认配置，且解析出的值来自默认 yaml。
func TestLoadMissingFileWritesDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}

	// 默认配置已写入磁盘
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("默认配置未写入: %v", err)
	}
	if string(content) != string(defaultConfigYAML) {
		t.Fatal("写入的默认配置与嵌入模板不一致")
	}

	// 解析结果应包含默认值（来自 yaml，而非 Go 侧兜底）
	if cfg.Bot.Name != "PlumeBot" {
		t.Errorf("Bot.Name = %q，期望 %q", cfg.Bot.Name, "PlumeBot")
	}
	if cfg.Onebot.WsURL != "ws://127.0.0.1:3001" {
		t.Errorf("Onebot.WsURL = %q，期望默认地址", cfg.Onebot.WsURL)
	}
	if cfg.Log.Level != "info" {
		t.Errorf("Log.Level = %q，期望 %q", cfg.Log.Level, "info")
	}
	if cfg.Control.Mode != "mention" {
		t.Errorf("Control.Mode = %q，期望 %q", cfg.Control.Mode, "mention")
	}
	if cfg.Middleware.RateLimit.Rate != 2 || cfg.Middleware.RateLimit.Burst != 20 ||
		cfg.Middleware.RateLimit.MaxWaitSeconds != 10 {
		t.Errorf("限流默认值 = %+v，期望 rate=2/burst=20/max_wait=10",
			cfg.Middleware.RateLimit)
	}
}

// 配置文件已存在时：不做 Go 侧兜底，空值/非法值原样保留（由消费包处理）。
func TestLoadExistingFileNoFallback(t *testing.T) {
	path := writeTempConfig(t,
		"bot:\n  name: \"\"\n"+
			"onebot:\n  ws_url: \"\"\n"+
			"middleware:\n  rate_limit:\n    rate: 0\n    burst: 0\n    max_wait_seconds: 0\n"+
			"llm:\n  timeout_seconds: 0\n  models:\n    - name: \"\"\n      provider: \"\"\n      base_url: \"\"\n      model: \"\"\n      max_tokens: 0\n  chat_model: \"\"\n  vision_model: \"\"\n"+
			"agent:\n  name: \"\"\n  description: \"\"\n  system_prompt: \"\"\n")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}

	if cfg.Bot.Name != "" {
		t.Errorf("Bot.Name 空值不应被改写，实际 %q", cfg.Bot.Name)
	}
	if cfg.Onebot.WsURL != "" {
		t.Errorf("Onebot.WsURL 空值不应被改写，实际 %q", cfg.Onebot.WsURL)
	}
	if got := cfg.Middleware.RateLimit.Rate; got != 0 {
		t.Errorf("Rate 零值不应被改写，实际 %v", got)
	}
	if got := cfg.Middleware.RateLimit.Burst; got != 0 {
		t.Errorf("Burst 零值不应被改写，实际 %v", got)
	}
	if got := cfg.Middleware.RateLimit.MaxWaitSeconds; got != 0 {
		t.Errorf("MaxWaitSeconds 零值不应被改写，实际 %v", got)
	}
	// LLM/Tools/Agent 空值同样不做 Go 侧改写
	if cfg.LLM.TimeoutSeconds != 0 {
		t.Errorf("LLM.TimeoutSeconds 零值不应被改写，实际 %v", cfg.LLM.TimeoutSeconds)
	}
	if len(cfg.LLM.Models) != 1 || cfg.LLM.Models[0].BaseURL != "" ||
		cfg.LLM.Models[0].Model != "" || cfg.LLM.Models[0].MaxTokens != 0 {
		t.Errorf("LLM.Models 空值不应被改写，实际 %+v", cfg.LLM.Models)
	}
	if cfg.LLM.ChatModel != "" || cfg.LLM.VisionModel != "" {
		t.Errorf("ChatModel/VisionModel 空值不应被改写，实际 %q/%q", cfg.LLM.ChatModel, cfg.LLM.VisionModel)
	}
	if cfg.Agent.Name != "" || cfg.Agent.Description != "" || cfg.Agent.SystemPrompt != "" {
		t.Errorf("Agent 空值不应被改写，实际 %+v", cfg.Agent)
	}
}

// 配置文件已存在时：合法值原样保留。
func TestLoadExistingFilePreservesValues(t *testing.T) {
	path := writeTempConfig(t,
		"bot:\n  name: TestBot\n"+
			"middleware:\n  rate_limit:\n    rate: 5\n    burst: 30\n    max_wait_seconds: 15\n")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}

	if cfg.Bot.Name != "TestBot" {
		t.Errorf("Bot.Name = %q，期望 %q", cfg.Bot.Name, "TestBot")
	}
	if got := cfg.Middleware.RateLimit.Rate; got != 5 {
		t.Errorf("Rate = %v，期望 5", got)
	}
	if got := cfg.Middleware.RateLimit.Burst; got != 30 {
		t.Errorf("Burst = %v，期望 30", got)
	}
	if got := cfg.Middleware.RateLimit.MaxWaitSeconds; got != 15 {
		t.Errorf("MaxWaitSeconds = %v，期望 15", got)
	}
}

// LLM/Tools/Agent 各字段的合法值解析，temperature 以指针形式保留。
func TestLoadLLMToolsAgentValues(t *testing.T) {
	// 隔离宿主环境：本用例断言文件中的 api_key 原样保留，不受用户环境变量影响。
	t.Setenv(ModelAPIKeyEnvVar("chat"), "")
	t.Setenv(ModelAPIKeyEnvVar("vision"), "")
	t.Setenv(EnvSelfID, "")

	path := writeTempConfig(t,
		"llm:\n"+
			"  timeout_seconds: 30\n"+
			"  models:\n"+
			"    - name: chat\n"+
			"      provider: openai\n"+
			"      base_url: https://api.deepseek.com/v1\n"+
			"      api_key: sk-test-123\n"+
			"      model: deepseek-chat\n"+
			"      temperature: 0.7\n"+
			"      max_tokens: 512\n"+
			"    - name: vision\n"+
			"      provider: openai\n"+
			"      base_url: https://api.vision.com/v1\n"+
			"      api_key: sk-vision\n"+
			"      model: qwen-vl-plus\n"+
			"  chat_model: chat\n"+
			"  vision_model: vision\n"+
			"tools:\n"+
			"  enabled:\n"+
			"    - tool_a\n"+
			"    - tool_b\n"+
			"agent:\n"+
			"  name: TestAgent\n"+
			"  description: 测试描述\n"+
			"  system_prompt: 测试人设\n")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}

	if cfg.LLM.TimeoutSeconds != 30 {
		t.Errorf("LLM.TimeoutSeconds = %v，期望 30", cfg.LLM.TimeoutSeconds)
	}
	chat, ok := cfg.LLM.ChatEntry()
	if !ok || chat.BaseURL != "https://api.deepseek.com/v1" || chat.APIKey != "sk-test-123" ||
		chat.Model != "deepseek-chat" {
		t.Fatalf("chat 条目解析不符: %+v ok=%v", chat, ok)
	}
	if chat.Temperature == nil {
		t.Fatal("chat.Temperature 应为指针（已配置 0.7）")
	}
	if *chat.Temperature != 0.7 {
		t.Errorf("chat.Temperature = %v，期望 0.7", *chat.Temperature)
	}
	if chat.MaxTokens != 512 {
		t.Errorf("chat.MaxTokens = %v，期望 512", chat.MaxTokens)
	}
	vision, ok := cfg.LLM.VisionEntry()
	if !ok || vision.APIKey != "sk-vision" || vision.Model != "qwen-vl-plus" {
		t.Errorf("vision 条目解析不符: %+v ok=%v", vision, ok)
	}
	if len(cfg.Tools.Enabled) != 2 || cfg.Tools.Enabled[0] != "tool_a" || cfg.Tools.Enabled[1] != "tool_b" {
		t.Errorf("Tools.Enabled = %v，期望 [tool_a tool_b]", cfg.Tools.Enabled)
	}
	if cfg.Agent.Name != "TestAgent" {
		t.Errorf("Agent.Name = %q，期望 TestAgent", cfg.Agent.Name)
	}
	if cfg.Agent.Description != "测试描述" {
		t.Errorf("Agent.Description = %q，期望 测试描述", cfg.Agent.Description)
	}
	if cfg.Agent.SystemPrompt != "测试人设" {
		t.Errorf("Agent.SystemPrompt = %q，期望 测试人设", cfg.Agent.SystemPrompt)
	}
}

// 模型条目 api_key 环境变量（PLUMEBOT_APIKEY_<模型名大写>）非空时覆盖文件值；
// 每个模型条目独立读取自己的变量（chat/vision 各读各的），未被覆盖的条目保留文件值。
func TestLoadEnvModelAPIKeyOverrides(t *testing.T) {
	path := writeTempConfig(t,
		"llm:\n  models:\n    - name: chat\n      api_key: sk-file\n      model: some-model\n    - name: vision\n      api_key: sk-vision\n      model: qwen-vl-plus\n  chat_model: chat\n  vision_model: vision\n")
	t.Setenv(ModelAPIKeyEnvVar("chat"), "sk-env-chat")
	t.Setenv(ModelAPIKeyEnvVar("vision"), "sk-env-vision")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	chat, _ := cfg.LLM.ChatEntry()
	if chat.APIKey != "sk-env-chat" {
		t.Errorf("chat 条目 APIKey = %q，期望环境变量值 sk-env-chat", chat.APIKey)
	}
	vision, _ := cfg.LLM.VisionEntry()
	if vision.APIKey != "sk-env-vision" {
		t.Errorf("vision 条目 APIKey = %q，期望环境变量值 sk-env-vision", vision.APIKey)
	}
}

// 环境变量名为 PLUMEBOT_APIKEY_<模型名大写>：变量名只与模型 name 相关，与 chat_model 引用无关。
func TestModelAPIKeyEnvVarName(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"chat", "PLUMEBOT_APIKEY_CHAT"},
		{"vision", "PLUMEBOT_APIKEY_VISION"},
		{"deepseek-chat", "PLUMEBOT_APIKEY_DEEPSEEK-CHAT"},
	} {
		if got := ModelAPIKeyEnvVar(tc.name); got != tc.want {
			t.Errorf("ModelAPIKeyEnvVar(%q) = %q，期望 %q", tc.name, got, tc.want)
		}
	}
}

// 环境变量为空时视为未设置，保留文件中的 api_key。
func TestLoadEnvModelAPIKeyEmptyKeepsFile(t *testing.T) {
	path := writeTempConfig(t,
		"llm:\n  models:\n    - name: chat\n      api_key: sk-file\n      model: some-model\n  chat_model: chat\n")
	t.Setenv(ModelAPIKeyEnvVar("chat"), "")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	chat, _ := cfg.LLM.ChatEntry()
	if chat.APIKey != "sk-file" {
		t.Errorf("chat 条目 APIKey = %q，期望保留文件值 sk-file", chat.APIKey)
	}
}

// bot.self_id 环境变量 PLUMEBOT_SELFID 非空时覆盖文件值（与 NapCat 登录 QQ 号共用同一来源）。
func TestLoadEnvSelfIDOverrides(t *testing.T) {
	path := writeTempConfig(t, "bot:\n  self_id: \"1527301260\"\n")
	t.Setenv(EnvSelfID, "10001")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.Bot.SelfID != "10001" {
		t.Errorf("Bot.SelfID = %q，期望环境变量值 10001", cfg.Bot.SelfID)
	}
}

// PLUMEBOT_SELFID 为空时视为未设置，保留文件中的 self_id。
func TestLoadEnvSelfIDEmptyKeepsFile(t *testing.T) {
	path := writeTempConfig(t, "bot:\n  self_id: \"1527301260\"\n")
	t.Setenv(EnvSelfID, "")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.Bot.SelfID != "1527301260" {
		t.Errorf("Bot.SelfID = %q，期望保留文件值 1527301260", cfg.Bot.SelfID)
	}
}

// temperature 缺省时指针应为 nil（消费方据此不传该参数）。
func TestLoadTemperatureNilWhenAbsent(t *testing.T) {
	path := writeTempConfig(t,
		"llm:\n  models:\n    - name: chat\n      model: some-model\n  chat_model: chat\n")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	chat, _ := cfg.LLM.ChatEntry()
	if chat.Temperature != nil {
		t.Errorf("Temperature 缺省应为 nil，实际 %v", *chat.Temperature)
	}
}

// 未知字段（顶层或嵌套）应被忽略，不影响解析。
func TestLoadUnknownFieldsIgnored(t *testing.T) {
	path := writeTempConfig(t,
		"unknown_top: 1\n"+
			"llm:\n  chat_model: chat\n  unknown_nested: hello\n")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("未知字段不应导致加载失败: %v", err)
	}
	if cfg.LLM.ChatModel != "chat" {
		t.Errorf("LLM.ChatModel = %q，期望 chat", cfg.LLM.ChatModel)
	}
}

// 路径父目录不存在时，写入默认配置应自动创建目录。
func TestLoadMissingFileCreatesParentDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sub", "nested")
	path := filepath.Join(dir, "config.yaml")

	if _, err := Load(path); err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("默认配置应写入嵌套目录: %v", err)
	}
}

// admin 段（P7-001）解析：enabled/port/jwt_secret/token_ttl_seconds/web_dir。
func TestLoadAdminSection(t *testing.T) {
	path := writeTempConfig(t,
		"admin:\n"+
			"  enabled: true\n"+
			"  port: 9321\n"+
			"  jwt_secret: my-secret\n"+
			"  token_ttl_seconds: 3600\n"+
			"  web_dir: custom-web\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载 admin 配置失败: %v", err)
	}
	if !cfg.Admin.Enabled || cfg.Admin.Port != 9321 || cfg.Admin.JWTSecret != "my-secret" ||
		cfg.Admin.TokenTTLSeconds != 3600 || cfg.Admin.WebDir != "custom-web" {
		t.Fatalf("admin 段解析不符: %+v", cfg.Admin)
	}

	// 缺省 admin 段 → 各零值（enabled=false 为 fail-closed 默认，消费方兜底 port/ttl/web_dir）。
	path2 := writeTempConfig(t, "bot:\n  name: x\n")
	cfg2, err := Load(path2)
	if err != nil {
		t.Fatalf("加载无 admin 段配置失败: %v", err)
	}
	if cfg2.Admin.Enabled || cfg2.Admin.Port != 0 || cfg2.Admin.JWTSecret != "" ||
		cfg2.Admin.TokenTTLSeconds != 0 || cfg2.Admin.WebDir != "" {
		t.Fatalf("缺省 admin 段应零值: %+v", cfg2.Admin)
	}
}

// 嵌入的默认配置应包含全部配置节（与 Config 结构对应）。
func TestDefaultYAMLHasAllSections(t *testing.T) {
	content := string(defaultConfigYAML)
	for _, section := range []string{"bot:", "platform:", "onebot:", "qqbot:", "app_id:", "client_secret:", "sandbox:", "log:", "control:", "middleware:", "rate_limit:", "llm:", "models:", "chat_model:", "vision_model:", "prompt:", "native_multimodal:", "tools:", "agent:", "admin:", "update:"} {
		if !strings.Contains(content, section) {
			t.Errorf("默认配置缺少 %q 节", section)
		}
	}
}

// bot.platform 与 qqbot 段（P9-002）解析、空值保留及 PLUMEBOT_QQBOT_* 环境变量覆盖。
func TestLoadQQBotAndPlatformConfig(t *testing.T) {
	t.Run("解析文件值且空platform不做Go侧兜底", func(t *testing.T) {
		t.Setenv(EnvQQBotAppID, "")
		t.Setenv(EnvQQBotSecret, "")

		path := writeTempConfig(t,
			"bot:\n  name: BotA\n  platform: \"\"\n"+
				"qqbot:\n  app_id: \"10203040\"\n  client_secret: \"sec-file\"\n  sandbox: true\n")
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("加载配置失败: %v", err)
		}
		if cfg.Bot.Platform != "" {
			t.Fatalf("空 bot.platform 不应被 Go 侧改写，实际 %q", cfg.Bot.Platform)
		}
		if cfg.QQBot.AppID != "10203040" || cfg.QQBot.ClientSecret != "sec-file" || !cfg.QQBot.Sandbox {
			t.Fatalf("qqbot 段解析不符: %+v", cfg.QQBot)
		}
	})

	t.Run("PLUMEBOT_QQBOT_APPID与SECRET非空覆盖文件值", func(t *testing.T) {
		path := writeTempConfig(t,
			"bot:\n  platform: qqbot\n"+
				"qqbot:\n  app_id: \"file-id\"\n  client_secret: \"file-secret\"\n  sandbox: false\n")
		t.Setenv(EnvQQBotAppID, "env-app-id")
		t.Setenv(EnvQQBotSecret, "env-client-secret")

		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("加载配置失败: %v", err)
		}
		if cfg.Bot.Platform != "qqbot" {
			t.Fatalf("Bot.Platform = %q，期望 qqbot", cfg.Bot.Platform)
		}
		if cfg.QQBot.AppID != "env-app-id" || cfg.QQBot.ClientSecret != "env-client-secret" {
			t.Fatalf("环境变量应覆盖 qqbot 凭证，实际 %+v", cfg.QQBot)
		}
	})

	t.Run("环境变量为空时保留文件值", func(t *testing.T) {
		path := writeTempConfig(t,
			"qqbot:\n  app_id: \"keep-id\"\n  client_secret: \"keep-secret\"\n")
		t.Setenv(EnvQQBotAppID, "")
		t.Setenv(EnvQQBotSecret, "")

		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("加载配置失败: %v", err)
		}
		if cfg.QQBot.AppID != "keep-id" || cfg.QQBot.ClientSecret != "keep-secret" {
			t.Fatalf("空环境变量不应清空文件值，实际 %+v", cfg.QQBot)
		}
	})
}

// update 段（P8-002）解析与 IsEnabled 消费侧兜底。
func TestLoadUpdateSection(t *testing.T) {
	path := writeTempConfig(t,
		"update:\n"+
			"  enabled: false\n"+
			"  repo: custom/bot\n"+
			"  proxy_url: http://127.0.0.1:7890\n"+
			"  mirrors:\n"+
			"    - https://gh-proxy.com/\n"+
			"  allow_prerelease: true\n")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载 update 配置失败: %v", err)
	}
	if cfg.Update.Enabled == nil || *cfg.Update.Enabled || cfg.Update.IsEnabled() {
		t.Fatalf("显式 enabled=false 应禁用更新: %+v", cfg.Update)
	}
	if cfg.Update.Repo != "custom/bot" || cfg.Update.ProxyURL != "http://127.0.0.1:7890" ||
		len(cfg.Update.Mirrors) != 1 || cfg.Update.Mirrors[0] != "https://gh-proxy.com/" || !cfg.Update.AllowPrerelease {
		t.Fatalf("update 段解析不符: %+v", cfg.Update)
	}

	// 缺省 update 段 → Enabled=nil，IsEnabled 兜底 true。
	path2 := writeTempConfig(t, "bot:\n  name: x\n")
	cfg2, err := Load(path2)
	if err != nil {
		t.Fatalf("加载无 update 段配置失败: %v", err)
	}
	if cfg2.Update.Enabled != nil || !cfg2.Update.IsEnabled() {
		t.Fatalf("缺省 update.enabled 应为 nil 且 IsEnabled()=true: %+v", cfg2.Update)
	}
}

// LLMConfig 只读解析助手：ChatEntry 空 → models[0]；VisionEntry 空 → false；ByName 未命中 → false。
func TestLLMEntryHelpers(t *testing.T) {
	t.Run("ChatEntry 空引用取 models[0]", func(t *testing.T) {
		cfg := LLMConfig{
			Models:    []LLMModelConfig{{Name: "chat", Model: "a"}, {Name: "vision", Model: "b"}},
			ChatModel: "",
		}
		entry, ok := cfg.ChatEntry()
		if !ok || entry.Model != "a" {
			t.Errorf("ChatEntry 空引用应取 models[0]，实际 %+v ok=%v", entry, ok)
		}
	})
	t.Run("ChatEntry 按 name 命中", func(t *testing.T) {
		cfg := LLMConfig{
			Models:    []LLMModelConfig{{Name: "chat", Model: "a"}, {Name: "vision", Model: "b"}},
			ChatModel: "vision",
		}
		entry, _ := cfg.ChatEntry()
		if entry.Model != "b" {
			t.Errorf("ChatEntry 应按 name 命中，实际 %+v", entry)
		}
	})
	t.Run("ChatEntry 未命中报 false", func(t *testing.T) {
		cfg := LLMConfig{Models: []LLMModelConfig{{Name: "chat"}}, ChatModel: "nope"}
		if _, ok := cfg.ChatEntry(); ok {
			t.Error("ChatEntry 未命中应返回 false")
		}
	})
	t.Run("VisionEntry 空引用返回 false（描述关闭）", func(t *testing.T) {
		cfg := LLMConfig{Models: []LLMModelConfig{{Name: "chat"}}, VisionModel: ""}
		if _, ok := cfg.VisionEntry(); ok {
			t.Error("VisionEntry 空引用应返回 false")
		}
	})
	t.Run("VisionEntry 按 name 命中", func(t *testing.T) {
		cfg := LLMConfig{
			Models:      []LLMModelConfig{{Name: "chat"}, {Name: "vision", Model: "vl"}},
			VisionModel: "vision",
		}
		entry, ok := cfg.VisionEntry()
		if !ok || entry.Model != "vl" {
			t.Errorf("VisionEntry 应按 name 命中，实际 %+v ok=%v", entry, ok)
		}
	})
	t.Run("Models 空时任何引用返回 false", func(t *testing.T) {
		cfg := LLMConfig{}
		if _, ok := cfg.ChatEntry(); ok {
			t.Error("Models 空时 ChatEntry 应返回 false")
		}
		if _, ok := cfg.VisionEntry(); ok {
			t.Error("Models 空时 VisionEntry 应返回 false")
		}
	})
}

// RawWithoutEnv 应保留未叠加环境变量的原始 YAML 文件值，且与内存态互不污染。
func TestRawWithoutEnvPreservesFileValues(t *testing.T) {
	path := writeTempConfig(t,
		"bot:\n"+
			"  name: PlumeBot\n"+
			"  self_id: \"111222333\"\n"+
			"onebot:\n"+
			"  ws_url: ws://127.0.0.1:3001\n"+
			"  access_token: ob-file-token\n"+
			"qqbot:\n"+
			"  app_id: \"file-app-id\"\n"+
			"  client_secret: \"file-qq-secret\"\n"+
			"  sandbox: true\n"+
			"llm:\n"+
			"  models:\n"+
			"    - name: chat\n"+
			"      api_key: file-llm-key\n"+
			"      model: deepseek-chat\n"+
			"  chat_model: chat\n")

	t.Setenv(EnvSelfID, "999888777")
	t.Setenv(EnvQQBotAppID, "env-app-id")
	t.Setenv(EnvQQBotSecret, "env-qq-secret")
	t.Setenv(ModelAPIKeyEnvVar("chat"), "env-llm-key")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.Bot.SelfID != "999888777" || cfg.QQBot.AppID != "env-app-id" || cfg.QQBot.ClientSecret != "env-qq-secret" {
		t.Fatalf("内存态应应用环境变量覆盖, 实际: bot.self_id=%q qqbot=%+v", cfg.Bot.SelfID, cfg.QQBot)
	}
	if cfg.LLM.Models[0].APIKey != "env-llm-key" {
		t.Fatalf("内存态模型 api_key 应被覆盖, 实际: %q", cfg.LLM.Models[0].APIKey)
	}

	raw := cfg.RawWithoutEnv()
	if raw.Bot.SelfID != "111222333" || raw.Onebot.AccessToken != "ob-file-token" {
		t.Fatalf("RawWithoutEnv 应保留 onebot/self_id 文件原始值, 实际: bot=%+v onebot=%+v", raw.Bot, raw.Onebot)
	}
	if raw.QQBot.AppID != "file-app-id" || raw.QQBot.ClientSecret != "file-qq-secret" || !raw.QQBot.Sandbox {
		t.Fatalf("RawWithoutEnv 应保留 qqbot 文件原始值, 实际: %+v", raw.QQBot)
	}
	if raw.LLM.Models[0].APIKey != "file-llm-key" {
		t.Fatalf("RawWithoutEnv 应保留模型 api_key 文件原始值, 实际: %q", raw.LLM.Models[0].APIKey)
	}

	// 修改 raw 切片/字段不应反向污染 cfg 或后续 RawWithoutEnv 调用。
	raw.LLM.Models[0].APIKey = "mutated"
	if cfg.LLM.Models[0].APIKey != "env-llm-key" {
		t.Fatalf("修改 RawWithoutEnv 返回值不应污染 cfg: %q", cfg.LLM.Models[0].APIKey)
	}
	if again := cfg.RawWithoutEnv(); again.LLM.Models[0].APIKey != "file-llm-key" {
		t.Fatalf("再次调用 RawWithoutEnv 仍应返回原始文件值, 实际: %q", again.LLM.Models[0].APIKey)
	}
}

// 含连字符等非 [A-Z0-9_] 字符的模型名支持 POSIX 兼容下划线变量名（PLUMEBOT_APIKEY_PRO_CHAT），
// 且精确变量名（PLUMEBOT_APIKEY_PRO-CHAT）同时存在时优先。
func TestLookupModelAPIKeyEnvPOSIXFallback(t *testing.T) {
	if got := SanitizedModelAPIKeyEnvVar("pro-chat.v1"); got != "PLUMEBOT_APIKEY_PRO_CHAT_V1" {
		t.Fatalf("SanitizedModelAPIKeyEnvVar 不符, got=%q", got)
	}
	if got := SanitizedModelAPIKeyEnvVar("  "); got != "" {
		t.Fatalf("空白模型名应返回空串, got=%q", got)
	}

	path := writeTempConfig(t,
		"llm:\n  models:\n    - name: pro-chat\n      api_key: file-key\n      model: deepseek-reasoner\n  chat_model: pro-chat\n")

	t.Setenv("PLUMEBOT_APIKEY_PRO-CHAT", "")
	t.Setenv("PLUMEBOT_APIKEY_PRO_CHAT", "posix-env-key")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if got := cfg.LLM.Models[0].APIKey; got != "posix-env-key" {
		t.Fatalf("应回退命中 POSIX 兼容变量 PLUMEBOT_APIKEY_PRO_CHAT, 实际 %q", got)
	}

	// 精确变量名与下划线变量名同时存在时，精确变量名优先。
	t.Setenv("PLUMEBOT_APIKEY_PRO-CHAT", "exact-env-key")
	cfgExact, err := Load(path)
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if got := cfgExact.LLM.Models[0].APIKey; got != "exact-env-key" {
		t.Fatalf("精确变量名应优先于下划线兼容变量, 实际 %q", got)
	}
}

func TestLookupPlatformConfigEnv(t *testing.T) {
	envs := map[string]string{
		EnvQQBotAppID:                  "legacy-appid",
		"PLUMEBOT_QQBOT_APPID_QQBOT":   "named-default-appid",
		"PLUMEBOT_QQBOT_APPID_PROD_01": "prod-appid",
		EnvSelfID:                      "10001",
		"PLUMEBOT_SELFID_NAPCAT_ALT":   "20002",
	}
	lookup := func(k string) string { return envs[k] }

	// 1. 同名配置优先匹配按名变量。
	if val, envName := LookupPlatformConfigEnv(EnvQQBotAppIDPrefix, "qqbot", EnvQQBotAppID, "qqbot", lookup); val != "named-default-appid" || envName != "PLUMEBOT_QQBOT_APPID_QQBOT" {
		t.Fatalf("默认配置应优先按名变量, 实际 val=%q env=%q", val, envName)
	}

	// 2. 归一化匹配（prod-01 -> PROD_01）。
	if val, envName := LookupPlatformConfigEnv(EnvQQBotAppIDPrefix, "prod-01", EnvQQBotAppID, "qqbot", lookup); val != "prod-appid" || envName != "PLUMEBOT_QQBOT_APPID_PROD_01" {
		t.Fatalf("归一化按名变量未命中, 实际 val=%q env=%q", val, envName)
	}

	// 3. 新建其他配置名绝不回退旧全局环境变量。
	if val, envName := LookupPlatformConfigEnv(EnvQQBotAppIDPrefix, "qqbot-other", EnvQQBotAppID, "qqbot", lookup); val != "" || envName != "" {
		t.Fatalf("非默认配置不应串扰旧全局环境变量, 实际 val=%q env=%q", val, envName)
	}

	// 4. 默认配置未设按名变量时，回退旧全局环境变量。
	if val, envName := LookupPlatformConfigEnv(EnvSelfIDPrefix, "onebot", EnvSelfID, "onebot", lookup); val != "10001" || envName != EnvSelfID {
		t.Fatalf("默认配置应回退旧全局环境变量, 实际 val=%q env=%q", val, envName)
	}
	if val, envName := LookupPlatformConfigEnv(EnvSelfIDPrefix, "napcat-alt", EnvSelfID, "onebot", lookup); val != "20002" || envName != "PLUMEBOT_SELFID_NAPCAT_ALT" {
		t.Fatalf("napcat-alt 应命中自身按名变量, 实际 val=%q env=%q", val, envName)
	}
}

func TestLoadContainerEnvOverridesAndAdminHostValidation(t *testing.T) {
	path := writeTempConfig(t,
		"onebot:\n  ws_url: ws://127.0.0.1:3001\n"+
			"admin:\n  enabled: true\n  host: 127.0.0.1\n  port: 9321\n"+
			"update:\n  enabled: true\n")

	t.Setenv(EnvAdminHost, "0.0.0.0")
	t.Setenv(EnvOneBotWsURL, "ws://napcat:3001")
	t.Setenv(EnvUpdateEnabled, "false")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if cfg.Admin.Host != "0.0.0.0" {
		t.Fatalf("Admin.Host = %q, want 0.0.0.0", cfg.Admin.Host)
	}
	if cfg.Onebot.WsURL != "ws://napcat:3001" {
		t.Fatalf("Onebot.WsURL = %q, want ws://napcat:3001", cfg.Onebot.WsURL)
	}
	if cfg.Update.IsEnabled() {
		t.Fatalf("Update.IsEnabled() = true, want false")
	}

	raw := cfg.RawWithoutEnv()
	if raw.Admin.Host != "127.0.0.1" || raw.Onebot.WsURL != "ws://127.0.0.1:3001" || !raw.Update.IsEnabled() {
		t.Fatalf("RawWithoutEnv 不应受容器环境变量污染: admin=%+v onebot=%+v update=%+v", raw.Admin, raw.Onebot, raw.Update)
	}

	if err := Validate(cfg); err != nil {
		t.Fatalf("合法 admin.host=0.0.0.0 不应校验失败: %v", err)
	}
	cfg.Admin.Host = "::"
	if err := Validate(cfg); err != nil {
		t.Fatalf("合法 admin.host=:: 不应校验失败: %v", err)
	}
	for _, badHost := range []string{"0.0.0.0:9321", "http://0.0.0.0", "invalid host"} {
		cfg.Admin.Host = badHost
		if err := Validate(cfg); err == nil {
			t.Errorf("非法 admin.host=%q 应校验失败", badHost)
		}
	}
}
