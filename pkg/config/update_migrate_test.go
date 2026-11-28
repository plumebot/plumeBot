package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const legacyConfigWithComments = `# 用户头部注释
bot:
  name: MyBot # 行内自定义注释
  self_id: "" # 保留空值

llm:
  models:
    - name: chat
      model: deepseek-chat
      api_key: "" # 由环境变量注入，不得写入文件
    # - name: vision
    #   model: qwen-vl-plus
  chat_model: chat

tools:
  enabled: [] # 用户刻意禁用全部工具
`

func TestLoadWithUpdateCheckNoMarkerDoesNotTouchConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	dataDir := filepath.Join(dir, "data")
	if err := os.WriteFile(cfgPath, []byte(legacyConfigWithComments), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadWithUpdateCheck(cfgPath, dataDir)
	if err != nil {
		t.Fatalf("常规加载不应失败: %v", err)
	}
	if !cfg.Update.IsEnabled() {
		t.Fatal("未配置 update 段时 IsEnabled 应兜底为 true")
	}

	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != legacyConfigWithComments {
		t.Fatalf("无更新标记时严禁修改原配置文件，实际内容:\n%s", string(after))
	}
	if _, err := os.Stat(cfgPath + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("未改写配置时不应生成 .bak 备份: err=%v", err)
	}
}

func TestLoadWithUpdateCheckAddsMissingUpdateSectionLosslessly(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	dataDir := filepath.Join(dir, "data")
	if err := os.WriteFile(cfgPath, []byte(legacyConfigWithComments), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteUpdatePending(dataDir, "v0.1.0", "v0.2.0"); err != nil {
		t.Fatalf("写入更新标记失败: %v", err)
	}

	t.Setenv(ModelAPIKeyEnvVar("chat"), "sk-super-secret-env")
	t.Setenv(EnvSelfID, "99887766")
	t.Setenv(EnvQQBotAppID, "qq-app-env-only")
	t.Setenv(EnvQQBotSecret, "qq-secret-env-only")

	cfg, err := LoadWithUpdateCheck(cfgPath, dataDir)
	if err != nil {
		t.Fatalf("更新后首启加载失败: %v", err)
	}

	chat, ok := cfg.LLM.ChatEntry()
	if !ok || chat.APIKey != "sk-super-secret-env" {
		t.Fatalf("内存配置应生效环境变量 api_key，实际 %+v", chat)
	}
	if cfg.Bot.SelfID != "99887766" {
		t.Fatalf("内存配置应生效环境变量 self_id，实际 %q", cfg.Bot.SelfID)
	}
	if cfg.QQBot.AppID != "qq-app-env-only" || cfg.QQBot.ClientSecret != "qq-secret-env-only" {
		t.Fatalf("内存配置应生效环境变量 qqbot 凭证，实际 %+v", cfg.QQBot)
	}
	if !cfg.Update.IsEnabled() || cfg.Update.Repo != DefaultUpdateRepo {
		t.Fatalf("补全后的 update 段解析异常: %+v", cfg.Update)
	}
	if len(cfg.Tools.Enabled) != 0 {
		t.Fatalf("用户空数组 tools.enabled: [] 应保持为空，实际 %v", cfg.Tools.Enabled)
	}

	afterBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	after := string(afterBytes)

	for _, mustKeep := range []string{
		"# 用户头部注释",
		"# 行内自定义注释",
		"# - name: vision",
		"enabled: []",
		"platform: \"\"",
		"qqbot:",
		"sandbox: false",
		"update:",
		"repo: plumebot/plumeBot",
		"allow_prerelease: false",
	} {
		if !strings.Contains(after, mustKeep) {
			t.Errorf("补全后的文件缺少预期内容 %q:\n%s", mustKeep, after)
		}
	}
	for _, secret := range []string{"sk-super-secret-env", "99887766", "qq-app-env-only", "qq-secret-env-only"} {
		if strings.Contains(after, secret) {
			t.Errorf("严禁把环境变量值 %q 回写进配置文件:\n%s", secret, after)
		}
	}

	bakBytes, err := os.ReadFile(cfgPath + ".bak")
	if err != nil {
		t.Fatalf("应生成 .bak 备份文件: %v", err)
	}
	if string(bakBytes) != legacyConfigWithComments {
		t.Fatalf(".bak 备份内容应与更新前一致:\n%s", string(bakBytes))
	}
	if _, err := os.Stat(UpdatePendingPath(dataDir)); !os.IsNotExist(err) {
		t.Fatalf("补全成功后应删除更新标记，stat err=%v", err)
	}
}

func TestLoadWithUpdateCheckAddsOnlyMissingSubKeys(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	dataDir := filepath.Join(dir, "data")
	partial := `llm:
  models:
    - name: chat
      model: deepseek-chat
qqbot:
  sandbox: true
update:
  enabled: false
  mirrors:
    - https://mirror.example.com/
`
	if err := os.WriteFile(cfgPath, []byte(partial), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteUpdatePending(dataDir, "v0.1.0", "v0.2.0"); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadWithUpdateCheck(cfgPath, dataDir)
	if err != nil {
		t.Fatalf("局部 update 段补全失败: %v", err)
	}
	if !cfg.QQBot.Sandbox {
		t.Fatal("已有 qqbot.sandbox=true 不应被覆盖为 false")
	}
	if cfg.Update.IsEnabled() {
		t.Fatal("已有 update.enabled=false 不应被覆盖为 true")
	}
	if len(cfg.Update.Mirrors) != 1 || cfg.Update.Mirrors[0] != "https://mirror.example.com/" {
		t.Fatalf("已有 mirrors 不应被覆盖: %v", cfg.Update.Mirrors)
	}
	if cfg.Update.Repo != DefaultUpdateRepo {
		t.Fatalf("缺失的 repo 应从默认模板补全，实际 %q", cfg.Update.Repo)
	}
}

func TestLoadWithUpdateCheckAllRequiredPresentNoBackup(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	dataDir := filepath.Join(dir, "data")
	if err := os.WriteFile(cfgPath, defaultConfigYAML, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteUpdatePending(dataDir, "v0.1.0", "v0.2.0"); err != nil {
		t.Fatal(err)
	}

	if _, err := LoadWithUpdateCheck(cfgPath, dataDir); err != nil {
		t.Fatalf("加载完整配置失败: %v", err)
	}
	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(defaultConfigYAML) {
		t.Fatal("所有必要键已存在时不应改写原文件")
	}
	if _, err := os.Stat(cfgPath + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("未改写配置时不应生成 .bak: %v", err)
	}
	if _, err := os.Stat(UpdatePendingPath(dataDir)); !os.IsNotExist(err) {
		t.Fatalf("完成后应删除更新标记: %v", err)
	}
}

func TestLoadWithUpdateCheckBrokenConfigPreservesFileAndMarker(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
	}{
		{"语法损坏", "llm:\n  models: [unclosed\n"},
		{"update类型错误", "llm:\n  models:\n    - name: chat\n      model: m1\nupdate: not-a-map\n"},
		{"qqbot类型错误", "llm:\n  models:\n    - name: chat\n      model: m1\nqqbot: not-a-map\n"},
		{"bot类型错误", "bot: not-a-map\nllm:\n  models:\n    - name: chat\n      model: m1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cfgPath := filepath.Join(dir, "config.yaml")
			dataDir := filepath.Join(dir, "data")
			if err := os.WriteFile(cfgPath, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := WriteUpdatePending(dataDir, "v0.1.0", "v0.2.0"); err != nil {
				t.Fatal(err)
			}

			if _, err := LoadWithUpdateCheck(cfgPath, dataDir); err == nil {
				t.Fatalf("%s 应返回错误", tc.name)
			}
			after, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != tc.content {
				t.Fatalf("报错时严禁覆盖原文件:\n%s", string(after))
			}
			if _, err := os.Stat(UpdatePendingPath(dataDir)); err != nil {
				t.Fatalf("补全失败时应保留更新标记以便修复后重试: %v", err)
			}
		})
	}
}

func TestLoadWithUpdateCheckMissingConfigWritesDefaultAndClearsMarker(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	dataDir := filepath.Join(dir, "data")
	if err := WriteUpdatePending(dataDir, "v0.1.0", "v0.2.0"); err != nil {
		t.Fatal(err)
	}

	if _, err := LoadWithUpdateCheck(cfgPath, dataDir); err != nil {
		t.Fatalf("缺失配置文件应写入默认模板: %v", err)
	}
	if _, err := os.Stat(cfgPath); err != nil {
		t.Fatalf("应生成默认 config.yaml: %v", err)
	}
	if _, err := os.Stat(UpdatePendingPath(dataDir)); !os.IsNotExist(err) {
		t.Fatalf("完成后应清除更新标记: %v", err)
	}
}

func TestValidateAndCheckFile(t *testing.T) {
	t.Run("默认模板通过 CheckFile", func(t *testing.T) {
		path := writeTempConfig(t, string(defaultConfigYAML))
		if err := CheckFile(path); err != nil {
			t.Fatalf("默认模板应通过 CheckFile: %v", err)
		}
	})

	t.Run("缺失文件只读失败且不创建", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing.yaml")
		if err := CheckFile(missing); err == nil {
			t.Fatal("缺失文件应返回错误")
		}
		if _, err := os.Stat(missing); !os.IsNotExist(err) {
			t.Fatalf("CheckFile 不应创建文件: %v", err)
		}
	})

	baseValid := func() *Config {
		return &Config{
			LLM: LLMConfig{
				Models:    []LLMModelConfig{{Name: "chat", Model: "deepseek-chat"}},
				ChatModel: "chat",
			},
		}
	}

	invalidCases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"nil配置", func(c *Config) {}},
		{"无models", func(c *Config) { c.LLM.Models = nil }},
		{"chat_model未命中", func(c *Config) { c.LLM.ChatModel = "missing" }},
		{"model为空", func(c *Config) { c.LLM.Models[0].Model = "  " }},
		{"非法ws_url协议", func(c *Config) { c.Onebot.WsURL = "http://127.0.0.1:3001" }},
		{"非法ws_url无host", func(c *Config) { c.Onebot.WsURL = "ws://" }},
		{"非法bot.platform枚举", func(c *Config) { c.Bot.Platform = "wechat" }},
		{"非法bot.platform纯空白", func(c *Config) { c.Bot.Platform = "   " }},
		{"qqbot缺少app_id", func(c *Config) { c.Bot.Platform = "qqbot"; c.QQBot.ClientSecret = "sec" }},
		{"qqbot缺少client_secret", func(c *Config) { c.Bot.Platform = "qqbot"; c.QQBot.AppID = "1020" }},
		{"非法log.level", func(c *Config) { c.Log.Level = "trace" }},
		{"非法control.mode", func(c *Config) { c.Control.Mode = "always" }},
		{"非法quiet_hours_start", func(c *Config) { c.Control.State.QuietHoursStart = "25:00" }},
		{"非法quiet_hours_end", func(c *Config) { c.Control.State.QuietHoursEnd = "9:00" }},
		{"admin.port超上限", func(c *Config) { c.Admin.Port = MaxAdminPort + 1 }},
		{"非法update.repo格式", func(c *Config) { c.Update.Repo = "https://github.com/a/b" }},
		{"非法update.repo缺斜杠", func(c *Config) { c.Update.Repo = "plumebot" }},
		{"非法update.proxy_url协议", func(c *Config) { c.Update.ProxyURL = "ftp://127.0.0.1:21" }},
		{"非法update.mirrors空元素", func(c *Config) { c.Update.Mirrors = []string{""} }},
		{"非法update.mirrors协议", func(c *Config) { c.Update.Mirrors = []string{"socks5://127.0.0.1:1080"} }},
		{"非法admin.web_dir点路径", func(c *Config) { c.Admin.WebDir = "." }},
		{"非法admin.web_dir上级路径", func(c *Config) { c.Admin.WebDir = ".." }},
		{"非法admin.web_dir根目录", func(c *Config) { c.Admin.WebDir = string(filepath.Separator) }},
		{"非法admin.web_dir命中data", func(c *Config) { c.Admin.WebDir = "data" }},
		{"非法admin.web_dir命中data子目录", func(c *Config) { c.Admin.WebDir = filepath.Join("data", "sub") }},
		{"非法admin.web_dir命中plugins", func(c *Config) { c.Admin.WebDir = "plugins" }},
		{"非法admin.web_dir命中config.yaml", func(c *Config) { c.Admin.WebDir = "config.yaml" }},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			var cfg *Config
			if tc.name != "nil配置" {
				cfg = baseValid()
				tc.mutate(cfg)
			}
			if err := Validate(cfg); err == nil {
				t.Fatalf("%s 应被 Validate 拦截", tc.name)
			}
		})
	}

	t.Run("合法自定义admin.web_dir通过校验", func(t *testing.T) {
		cfg := baseValid()
		cfg.Admin.WebDir = "custom-web"
		if err := Validate(cfg); err != nil {
			t.Fatalf("合法 admin.web_dir 应通过 Validate: %v", err)
		}
	})

	t.Run("两阶段Validate允许onebot留空qqbot但qqbot必填密钥", func(t *testing.T) {
		cfgOneBot := baseValid()
		cfgOneBot.Bot.Platform = "onebot"
		if err := Validate(cfgOneBot); err != nil {
			t.Fatalf("onebot 模式应允许 qqbot 段留空: %v", err)
		}

		cfgQQBot := baseValid()
		cfgQQBot.Bot.Platform = "qqbot"
		cfgQQBot.QQBot = QQBotConfig{AppID: "102030", ClientSecret: "sec-xyz", Sandbox: true}
		if err := Validate(cfgQQBot); err != nil {
			t.Fatalf("填齐凭证的 qqbot 模式应通过 Validate: %v", err)
		}

		// CheckFile 支持经环境变量注入 qqbot 凭证通过校验
		qqYAML := "bot:\n  platform: qqbot\nllm:\n  models:\n    - name: chat\n      model: deepseek-chat\n  chat_model: chat\n"
		qqPath := writeTempConfig(t, qqYAML)
		t.Setenv(EnvQQBotAppID, "")
		t.Setenv(EnvQQBotSecret, "")
		if err := CheckFile(qqPath); err == nil {
			t.Fatal("bot.platform=qqbot 且无凭证时 CheckFile 应报错")
		}
		t.Setenv(EnvQQBotAppID, "env-id")
		t.Setenv(EnvQQBotSecret, "env-sec")
		if err := CheckFile(qqPath); err != nil {
			t.Fatalf("环境变量提供凭证后 CheckFile 应通过: %v", err)
		}
	})

	t.Run("CheckFile内存模拟补全且绝不写盘", func(t *testing.T) {
		path := writeTempConfig(t, legacyConfigWithComments)
		if err := CheckFile(path); err != nil {
			t.Fatalf("旧版有效配置应通过 CheckFile: %v", err)
		}

		// 模拟新版本在 requiredKeys 新增必填字段时，仅在内存补全即可通过预检，且磁盘文件零改动。
		minimalOld := "bot:\n  name: OldBot\n"
		oldPath := writeTempConfig(t, minimalOld)
		if err := CheckFile(oldPath); err == nil {
			t.Fatal("缺少 llm.models 且未列入 requiredKeys 时 CheckFile 应报错")
		}
		if err := checkConfigWithRequiredKeys(oldPath, [][]string{
			{"llm", "models"},
			{"llm", "chat_model"},
			{"update", "enabled"},
		}); err != nil {
			t.Fatalf("内存模拟补全必要键后应通过校验: %v", err)
		}
		after, err := os.ReadFile(oldPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != minimalOld {
			t.Fatalf("CheckFile 不得修改原文件，实际内容:\n%s", string(after))
		}
		if _, err := os.Stat(oldPath + ".bak"); !os.IsNotExist(err) {
			t.Fatalf("CheckFile 不得生成 .bak 备份: %v", err)
		}
	})

	t.Run("CheckFile拦截update字段类型错误", func(t *testing.T) {
		bad := "llm:\n  models:\n    - name: chat\n      model: m1\n  chat_model: chat\nupdate: not-a-map\n"
		path := writeTempConfig(t, bad)
		if err := CheckFile(path); err == nil {
			t.Fatal("update 类型错误应被 CheckFile 拦截")
		}
	})
}
