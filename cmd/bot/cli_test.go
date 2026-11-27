package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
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
			{"无模型列表", "bot:\n  name: x\n"},
			{"chat_model未命中", "llm:\n  models:\n    - name: chat\n      model: m1\n  chat_model: nope\n"},
			{"model为空", "llm:\n  models:\n    - name: chat\n      model: \"   \"\n  chat_model: chat\n"},
			{"非法control.mode", "control:\n  mode: invalid\nllm:\n  models:\n    - name: chat\n      model: m1\n  chat_model: chat\n"},
			{"非法log.level", "log:\n  level: verbose\nllm:\n  models:\n    - name: chat\n      model: m1\n  chat_model: chat\n"},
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
}
