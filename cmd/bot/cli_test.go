package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/qqbot"
	"plumebot/internal/infra/sqlite"
)

const validMinimalConfig = `bot:
  name: TestBot
log:
  level: info
control:
  mode: mention
llm:
  models:
    - name: chat
      model: deepseek-chat
  chat_model: chat
`

func TestHandleCLINoArgs(t *testing.T) {
	var out, errBuf bytes.Buffer
	if handled, code := handleCLI(nil, &out, &errBuf); handled || code != 0 {
		t.Fatalf("nil 参数应直接放行，实际 handled=%v code=%d", handled, code)
	}
	if handled, code := handleCLI([]string{}, &out, &errBuf); handled || code != 0 {
		t.Fatalf("空参数应直接放行，实际 handled=%v code=%d", handled, code)
	}
}

func TestHandleCLIVersion(t *testing.T) {
	for _, flagArg := range []string{"--version", "-version"} {
		var out, errBuf bytes.Buffer
		handled, code := handleCLI([]string{flagArg}, &out, &errBuf)
		if !handled || code != 0 {
			t.Fatalf("%s 返回 handled=%v code=%d，期望 true/0, stderr=%q", flagArg, handled, code, errBuf.String())
		}
		got := out.String()
		if !strings.Contains(got, "PlumeBot ") || !strings.Contains(got, runtime.GOOS+"/"+runtime.GOARCH) {
			t.Fatalf("%s 输出异常: %q", flagArg, got)
		}
	}
}

func TestHandleCLICheckConfig(t *testing.T) {
	t.Run("合法配置通过且不改写原文件", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(validMinimalConfig), 0o644); err != nil {
			t.Fatal(err)
		}

		var out, errBuf bytes.Buffer
		handled, code := handleCLI([]string{"--check-config", path}, &out, &errBuf)
		if !handled || code != 0 {
			t.Fatalf("期望通过，实际 handled=%v code=%d stderr=%q", handled, code, errBuf.String())
		}
		if !strings.Contains(out.String(), "配置校验通过") {
			t.Fatalf("stdout 缺少成功提示: %q", out.String())
		}

		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != validMinimalConfig {
			t.Fatalf("只读校验不应修改原文件:\n%s", string(after))
		}
	})

	t.Run("缺失文件报错且不生成默认模板", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing.yaml")
		var out, errBuf bytes.Buffer
		handled, code := handleCLI([]string{"--check-config", missing}, &out, &errBuf)
		if !handled || code != 1 {
			t.Fatalf("期望 exitCode=1，实际 handled=%v code=%d", handled, code)
		}
		if _, err := os.Stat(missing); !os.IsNotExist(err) {
			t.Fatalf("只读校验不应创建缺失文件，stat err=%v", err)
		}
	})

	t.Run("参数错误返回 exitCode 2", func(t *testing.T) {
		for _, args := range [][]string{
			{"--check-config="},
			{"--check-config", "   "},
			{"--check-config"},
			{"unknown-arg"},
		} {
			var out, errBuf bytes.Buffer
			handled, code := handleCLI(args, &out, &errBuf)
			if !handled || code != 2 {
				t.Errorf("args=%v 返回 handled=%v code=%d，期望 true/2", args, handled, code)
			}
		}
	})

	t.Run("非法配置内容均返回 exitCode 1", func(t *testing.T) {
		invalidCases := []struct {
			name    string
			content string
		}{
			{"空文件", "   \n"},
			{"损坏YAML", "llm:\n  models: [unclosed\n"},
			{"错误类型", "llm: not-a-mapping\n"},
			{"chat_model未命中", "llm:\n  models:\n    - name: chat\n      model: m1\n  chat_model: nope\n"},
			{"model为空", "llm:\n  models:\n    - name: chat\n      model: \"   \"\n  chat_model: chat\n"},
			{"非法control.mode", "control:\n  mode: invalid\nllm:\n  models:\n    - name: chat\n      model: m1\n  chat_model: chat\n"},
			{"非法log.level", "log:\n  level: verbose\nllm:\n  models:\n    - name: chat\n      model: m1\n  chat_model: chat\n"},
			{"非法bot.platform", "bot:\n  platform: wechat\n"},
		}

		for _, tc := range invalidCases {
			t.Run(tc.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "bad.yaml")
				if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
					t.Fatal(err)
				}
				var out, errBuf bytes.Buffer
				handled, code := handleCLI([]string{"--check-config", path}, &out, &errBuf)
				if !handled || code != 1 {
					t.Fatalf("%s 期望 handled=true code=1，实际 %v/%d stderr=%q", tc.name, handled, code, errBuf.String())
				}
			})
		}
	})

	t.Run("纯DB托管配置无models与qqbot凭证时CheckConfig放行", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "db_only.yaml")
		if err := os.WriteFile(path, []byte("bot:\n  name: TestBot\n  platform: qqbot\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var out, errBuf bytes.Buffer
		handled, code := handleCLI([]string{"--check-config", path}, &out, &errBuf)
		if !handled || code != 0 {
			t.Fatalf("纯 DB 托管配置期望通过，实际 handled=%v code=%d stderr=%q", handled, code, errBuf.String())
		}
	})
}

func TestCLILDFlagsBuild(t *testing.T) {
	tmpDir := t.TempDir()
	binName := "plumebot-test"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(tmpDir, binName)

	ldflags := "-X plumebot/pkg/version.Version=v1.2.3 -X plumebot/pkg/version.Commit=deadbeef -X plumebot/pkg/version.BuildTime=2026-11-26T12:00:00Z"
	buildCmd := exec.Command("go", "build", "-ldflags", ldflags, "-o", binPath, ".")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("编译测试二进制失败: %v\n%s", err, string(out))
	}

	verOut, err := exec.Command(binPath, "--version").CombinedOutput()
	if err != nil {
		t.Fatalf("--version 执行失败: %v\n%s", err, string(verOut))
	}
	for _, want := range []string{"v1.2.3", "deadbeef", "2026-11-26T12:00:00Z"} {
		if !strings.Contains(string(verOut), want) {
			t.Fatalf("--version 输出 %q 缺少 %q", string(verOut), want)
		}
	}

	cfgPath := filepath.Join(tmpDir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(validMinimalConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	chkOut, err := exec.Command(binPath, "--check-config", cfgPath).CombinedOutput()
	if err != nil {
		t.Fatalf("--check-config 执行失败: %v\n%s", err, string(chkOut))
	}
	if !strings.Contains(string(chkOut), "配置校验通过") {
		t.Fatalf("--check-config 输出异常: %q", string(chkOut))
	}

	missingPath := filepath.Join(tmpDir, "nonexistent.yaml")
	if err := exec.Command(binPath, "--check-config", missingPath).Run(); err == nil {
		t.Fatal("--check-config 对不存在文件应返回非零退出码")
	}
	if _, err := os.Stat(missingPath); !os.IsNotExist(err) {
		t.Fatalf("只读检查不应创建缺失文件: %v", err)
	}

	bindCmd := exec.Command(binPath, "--bind-platform", "qqbot")
	bindCmd.Dir = tmpDir
	bindOut, err := bindCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("--bind-platform 执行失败: %v\n%s", err, string(bindOut))
	}
	if !strings.Contains(string(bindOut), "onebot -> qqbot") {
		t.Fatalf("--bind-platform 输出异常: %q", string(bindOut))
	}
}

func TestHandleCLIBindPlatform(t *testing.T) {
	t.Run("无记录切onebot保留既有定时计划_跨平台切换自动清理_同平台重复不清理", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		dataDir := filepath.Join(dir, "data")
		if err := os.WriteFile(cfgPath, []byte("agent:\n  name: AlphaBot\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		seedSchedule := func(id string) {
			t.Helper()
			s, err := sqlite.Open(dataDir)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := s.UpsertPluginSchedule(context.Background(), entity.PluginSchedule{
				Plugin: "remind", ID: id, FireAt: 2500, GroupID: "123456", UserID: "10001", CreatedAt: 1000,
			}, 10, 10); err != nil {
				t.Fatal(err)
			}
		}
		countSchedules := func() int {
			t.Helper()
			s, err := sqlite.Open(dataDir)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			list, err := s.ListPluginSchedules(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			return len(list)
		}
		readBoundPlatform := func(agent string) string {
			t.Helper()
			s, err := sqlite.Open(dataDir)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ap, err := s.GetAgentPlatform(context.Background(), agent)
			if err != nil {
				t.Fatalf("读取 %s 平台绑定失败: %v", agent, err)
			}
			return ap.Platform
		}

		// 1. 预置存量 onebot 定时计划，无 agent_platform 记录时执行 --bind-platform onebot：不清理计划。
		seedSchedule("legacy-1")
		var out, errBuf bytes.Buffer
		handled, code := handleCLIWithPaths([]string{"--bind-platform", "onebot"}, &out, &errBuf, cfgPath, dataDir)
		if !handled || code != 0 {
			t.Fatalf("期望成功，实际 handled=%v code=%d stderr=%q", handled, code, errBuf.String())
		}
		if got := readBoundPlatform("AlphaBot"); got != entity.PlatformOneBot {
			t.Fatalf("绑定平台 = %q，期望 onebot", got)
		}
		if n := countSchedules(); n != 1 {
			t.Fatalf("绑定为默认同平台 onebot 不应清理既有计划，剩余=%d", n)
		}

		// 2. onebot -> qqbot：跨平台切换，清理存量计划并在输出中报告条数与重启提示。
		out.Reset()
		errBuf.Reset()
		handled, code = handleCLIWithPaths([]string{"--bind-platform", "qqbot"}, &out, &errBuf, cfgPath, dataDir)
		if !handled || code != 0 {
			t.Fatalf("切换 qqbot 失败: handled=%v code=%d stderr=%q", handled, code, errBuf.String())
		}
		if got := readBoundPlatform("AlphaBot"); got != entity.PlatformQQBot {
			t.Fatalf("绑定平台 = %q，期望 qqbot", got)
		}
		if n := countSchedules(); n != 0 {
			t.Fatalf("跨平台切换后 plugin_schedules 应清空，剩余=%d", n)
		}
		if !strings.Contains(out.String(), "onebot -> qqbot") || !strings.Contains(out.String(), "1 条") || !strings.Contains(out.String(), "重启") {
			t.Fatalf("stdout 提示信息不完整: %q", out.String())
		}

		// 3. qqbot -> qqbot：同平台重复绑定，不应误清 qqbot 新建的定时计划。
		seedSchedule("qqbot-1")
		out.Reset()
		errBuf.Reset()
		handled, code = handleCLIWithPaths([]string{"--bind-platform", "qqbot"}, &out, &errBuf, cfgPath, dataDir)
		if !handled || code != 0 {
			t.Fatalf("重复绑定 qqbot 失败: handled=%v code=%d stderr=%q", handled, code, errBuf.String())
		}
		if n := countSchedules(); n != 1 {
			t.Fatalf("同平台重复绑定不应清理计划，剩余=%d", n)
		}

		// 4. qqbot -> onebot：切回 onebot，清理 qqbot 期间的定时计划。
		out.Reset()
		errBuf.Reset()
		handled, code = handleCLIWithPaths([]string{"--bind-platform", "onebot"}, &out, &errBuf, cfgPath, dataDir)
		if !handled || code != 0 {
			t.Fatalf("切回 onebot 失败: handled=%v code=%d stderr=%q", handled, code, errBuf.String())
		}
		if got := readBoundPlatform("AlphaBot"); got != entity.PlatformOneBot {
			t.Fatalf("绑定平台 = %q，期望 onebot", got)
		}
		if n := countSchedules(); n != 0 {
			t.Fatalf("qqbot -> onebot 应清理计划，剩余=%d", n)
		}
	})

	t.Run("缺失config.yaml时兜底默认AgentName且不创建配置文件", func(t *testing.T) {
		dir := t.TempDir()
		missingCfg := filepath.Join(dir, "config.yaml")
		dataDir := filepath.Join(dir, "data")

		var out, errBuf bytes.Buffer
		handled, code := handleCLIWithPaths([]string{"--bind-platform", "qqbot"}, &out, &errBuf, missingCfg, dataDir)
		if !handled || code != 0 {
			t.Fatalf("缺失 config.yaml 时应兜底 PlumeBot 成功绑定: handled=%v code=%d stderr=%q", handled, code, errBuf.String())
		}
		if _, err := os.Stat(missingCfg); !os.IsNotExist(err) {
			t.Fatalf("--bind-platform 不应创建缺失的 config.yaml: %v", err)
		}

		s, err := sqlite.Open(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		ap, err := s.GetAgentPlatform(context.Background(), "PlumeBot")
		if err != nil || ap.Platform != entity.PlatformQQBot {
			t.Fatalf("默认 Agent 绑定结果不符: %+v err=%v", ap, err)
		}
	})

	t.Run("配置残留bot.platform=qqbot时切回onebot输出预检提醒", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		dataDir := filepath.Join(dir, "data")
		if err := os.WriteFile(cfgPath, []byte("bot:\n  platform: qqbot\nagent:\n  name: AlphaBot\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		var out, errBuf bytes.Buffer
		handled, code := handleCLIWithPaths([]string{"--bind-platform", "onebot"}, &out, &errBuf, cfgPath, dataDir)
		if !handled || code != 0 {
			t.Fatalf("期望成功，实际 handled=%v code=%d stderr=%q", handled, code, errBuf.String())
		}
		if !strings.Contains(out.String(), "bot.platform=qqbot") {
			t.Fatalf("切回 onebot 时应提示检查残留 bot.platform=qqbot 配置，实际输出: %q", out.String())
		}
	})

	t.Run("存在DB活跃Agent时优先切换DB活跃Agent而非config.agent.name", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		dataDir := filepath.Join(dir, "data")
		if err := os.WriteFile(cfgPath, []byte("agent:\n  name: LegacyYAMLAgent\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		s, err := sqlite.Open(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.CreateAgent(context.Background(), entity.AgentProfile{
			Name:     "DBActiveAgent",
			IsActive: true,
			Platform: entity.PlatformOneBot,
		}); err != nil {
			s.Close()
			t.Fatal(err)
		}
		_ = s.Close()

		var out, errBuf bytes.Buffer
		handled, code := handleCLIWithPaths([]string{"--bind-platform", "qqbot"}, &out, &errBuf, cfgPath, dataDir)
		if !handled || code != 0 {
			t.Fatalf("绑定 DB 活跃 Agent 失败: handled=%v code=%d stderr=%q", handled, code, errBuf.String())
		}

		s2, err := sqlite.Open(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		defer s2.Close()
		ap, err := s2.GetAgentPlatform(context.Background(), "DBActiveAgent")
		if err != nil || ap.Platform != entity.PlatformQQBot {
			t.Fatalf("DBActiveAgent 应切换为 qqbot, 实际: %+v err=%v", ap, err)
		}
		if _, err := s2.GetAgentPlatform(context.Background(), "LegacyYAMLAgent"); err == nil {
			t.Fatal("不应去修改未被激活的 LegacyYAMLAgent")
		}
	})

	t.Run("非法枚举与参数冲突返回对应错误码", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		dataDir := filepath.Join(dir, "data")

		// 非法枚举 -> exitCode 1
		var out, errBuf bytes.Buffer
		handled, code := handleCLIWithPaths([]string{"--bind-platform", "wechat"}, &out, &errBuf, cfgPath, dataDir)
		if !handled || code != 1 {
			t.Fatalf("非法枚举期望 handled=true code=1，实际 %v/%d stderr=%q", handled, code, errBuf.String())
		}

		// 空值、缺失值、多标志冲突 -> exitCode 2
		for _, badArgs := range [][]string{
			{"--bind-platform="},
			{"--bind-platform", "   "},
			{"--bind-platform"},
			{"--version", "--bind-platform", "onebot"},
			{"--check-config", cfgPath, "--bind-platform", "onebot"},
			{"--lookup-qqbot-id", "80000000001", "--bind-platform", "onebot"},
		} {
			out.Reset()
			errBuf.Reset()
			handled, code = handleCLIWithPaths(badArgs, &out, &errBuf, cfgPath, dataDir)
			if !handled || code != 2 {
				t.Errorf("args=%v 期望 handled=true code=2，实际 %v/%d stderr=%q", badArgs, handled, code, errBuf.String())
			}
		}
	})
}

func TestHandleCLILookupQQBotID(t *testing.T) {
	t.Run("映射库不存在时只读提示且绝不创建目录或数据库文件", func(t *testing.T) {
		base := t.TempDir()
		missingDataDir := filepath.Join(base, "data-not-created")
		cfgPath := filepath.Join(base, "config.yaml")

		var out, errBuf bytes.Buffer
		handled, code := handleCLIWithPaths([]string{"--lookup-qqbot-id", "80000000001"}, &out, &errBuf, cfgPath, missingDataDir)
		if !handled || code != 0 {
			t.Fatalf("库不存在时应只读正常退出，实际 handled=%v code=%d stderr=%q", handled, code, errBuf.String())
		}
		if !strings.Contains(out.String(), "未找到映射记录") || !strings.Contains(out.String(), "尚未生成") {
			t.Fatalf("输出提示不符: %q", out.String())
		}
		if _, err := os.Stat(missingDataDir); !os.IsNotExist(err) {
			t.Fatalf("只读反查不应创建数据目录: %v", err)
		}
	})

	t.Run("双向反查800短号与原始openid及未命中提示", func(t *testing.T) {
		base := t.TempDir()
		dataDir := filepath.Join(base, "data")
		cfgPath := filepath.Join(base, "config.yaml")

		idmap, err := qqbot.OpenIDMap(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		grpShort, err := idmap.ResolveOrCreate(qqbot.IDKindGroup, "OPEN_GROUP_1")
		if err != nil {
			t.Fatal(err)
		}
		usrShort, err := idmap.ResolveOrCreate(qqbot.IDKindUser, "SHARED_OPEN_ID")
		if err != nil {
			t.Fatal(err)
		}
		botShort, err := idmap.ResolveOrCreate(qqbot.IDKindBot, "SHARED_OPEN_ID")
		if err != nil {
			t.Fatal(err)
		}
		_ = idmap.Close()

		// 1. 按 800... 短号反查。
		var out, errBuf bytes.Buffer
		handled, code := handleCLIWithPaths([]string{"--lookup-qqbot-id", grpShort}, &out, &errBuf, cfgPath, dataDir)
		if !handled || code != 0 {
			t.Fatalf("按短号反查失败: handled=%v code=%d stderr=%q", handled, code, errBuf.String())
		}
		if !strings.Contains(out.String(), "short_id="+grpShort) ||
			!strings.Contains(out.String(), "kind=group") ||
			!strings.Contains(out.String(), "openid=OPEN_GROUP_1") {
			t.Fatalf("按短号输出不符: %q", out.String())
		}

		// 2. 按 openid 反查全部匹配 kind 记录。
		out.Reset()
		errBuf.Reset()
		handled, code = handleCLIWithPaths([]string{"--lookup-qqbot-id", "SHARED_OPEN_ID"}, &out, &errBuf, cfgPath, dataDir)
		if !handled || code != 0 {
			t.Fatalf("按 openid 反查失败: handled=%v code=%d stderr=%q", handled, code, errBuf.String())
		}
		if !strings.Contains(out.String(), "short_id="+usrShort+" kind=user") ||
			!strings.Contains(out.String(), "short_id="+botShort+" kind=bot") {
			t.Fatalf("按 openid 应输出全部匹配记录，实际: %q", out.String())
		}

		// 3. 未命中记录。
		out.Reset()
		errBuf.Reset()
		handled, code = handleCLIWithPaths([]string{"--lookup-qqbot-id", "80099999999"}, &out, &errBuf, cfgPath, dataDir)
		if !handled || code != 0 || !strings.Contains(out.String(), "未找到映射记录") {
			t.Fatalf("未命中查询处理不符: handled=%v code=%d out=%q", handled, code, out.String())
		}

		// 4. 空参数与冲突返回码 2。
		for _, badArgs := range [][]string{
			{"--lookup-qqbot-id="},
			{"--lookup-qqbot-id", "   "},
			{"--lookup-qqbot-id"},
			{"--version", "--lookup-qqbot-id", "80000000001"},
		} {
			out.Reset()
			errBuf.Reset()
			handled, code = handleCLIWithPaths(badArgs, &out, &errBuf, cfgPath, dataDir)
			if !handled || code != 2 {
				t.Errorf("args=%v 期望 handled=true code=2，实际 %v/%d stderr=%q", badArgs, handled, code, errBuf.String())
			}
		}
	})
}
