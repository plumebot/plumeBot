package logger

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// capture 安装一个写内存缓冲的全局 logger，返回缓冲与恢复函数。
// 仅测试用：直接替换包级 zl（同包可访问），defer restore 避免污染其他用例。
func capture(t *testing.T) (*bytes.Buffer, func()) {
	t.Helper()
	buf := &bytes.Buffer{}
	enc := zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig())
	core := zapcore.NewCore(enc, zapcore.AddSync(buf), zapcore.DebugLevel)
	old := zl
	zl = zap.New(core)
	return buf, func() { zl = old }
}

// TestContextInjectsFields 验证 Context 注入的派生 logger 携带 trace_id 等字段。
func TestContextInjectsFields(t *testing.T) {
	buf, restore := capture(t)
	defer restore()

	ctx := Context(context.Background(), S("trace_id", "group:123456"))
	From(ctx).Info("命中", S("k", "v"))

	got := buf.String()
	if !strings.Contains(got, `"trace_id":"group:123456"`) {
		t.Fatalf("派生 logger 未携带 trace_id，输出：%s", got)
	}
	if !strings.Contains(got, `"k":"v"`) {
		t.Fatalf("调用点字段丢失，输出：%s", got)
	}
	if !strings.Contains(got, `"msg":"命中"`) {
		t.Fatalf("消息体丢失，输出：%s", got)
	}
}

// TestFromFallsBackToGlobal 验证未注入时 From 回退全局 logger（渐进接入 trace_id 的前提）。
func TestFromFallsBackToGlobal(t *testing.T) {
	buf, restore := capture(t)
	defer restore()

	From(context.Background()).Info("回退全局")

	if !strings.Contains(buf.String(), "回退全局") {
		t.Fatalf("From 未回退到全局 logger，输出：%s", buf.String())
	}
}

// TestFromWithoutInitIsSafe 验证未 Init（zl==nil）时 From/Context 不返回 nil 且不 panic。
func TestFromWithoutInitIsSafe(t *testing.T) {
	old := zl
	zl = nil
	defer func() { zl = old }()

	l := From(context.Background())
	if l == nil {
		t.Fatal("From 不应返回 nil（调用方无需判空）")
	}
	l.Info("no-op")

	ctx := Context(context.Background(), S("trace_id", "private:10001"))
	if got := From(ctx); got == nil {
		t.Fatal("未 Init 时 Context 注入的 logger 不应为 nil")
	} else {
		got.Warn("no-op")
	}
}

// TestDirMatchesDefaults 验证 Dir 返回与 withDefaults 一致的默认目录（~/.plumebot/logs）。
func TestDirMatchesDefaults(t *testing.T) {
	want := withDefaults(Config{}).Dir
	if got := Dir(); got != want {
		t.Fatalf("Dir()=%q，期望 %q", got, want)
	}
	if !strings.HasSuffix(filepath.ToSlash(want), ".plumebot/logs") {
		t.Fatalf("默认日志目录不符：%q", want)
	}
}

// TestInitCustomDirIsolatesGinAndCloseReleasesHandles 验证 Init 自定义目录时 Dir() 与 GinAccessWriter
// 均跟随该目录，且 Close() 释放全部文件句柄后可正常删除目录（含 Windows）。
func TestInitCustomDirIsolatesGinAndCloseReleasesHandles(t *testing.T) {
	dir, err := os.MkdirTemp("", "plumebot-logger-close-*")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}
	defer os.RemoveAll(dir)

	Init(Config{Level: "info", Dir: dir})
	if got := Dir(); got != dir {
		t.Fatalf("Init 后 Dir()=%q，期望 %q", got, dir)
	}

	Info("测试业务日志", S("k", "v"))
	if _, err := GinAccessWriter().Write([]byte("gin line\n")); err != nil {
		t.Fatalf("GinAccessWriter 写入失败: %v", err)
	}

	for _, name := range []string{"info.log", "gin.log"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("期望日志文件 %s 落盘于自定义目录 %s: %v", name, dir, err)
		}
	}

	if err := Close(); err != nil {
		t.Fatalf("Close() 返回错误: %v", err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("Close() 后删除临时日志目录失败（句柄未释放）: %v", err)
	}

	wantDefault := withDefaults(Config{}).Dir
	if got := Dir(); got != wantDefault {
		t.Fatalf("Close 后 Dir()=%q，期望回退默认 %q", got, wantDefault)
	}
}

func TestEnvLogDirOverridesDefault(t *testing.T) {
	customDir := filepath.Join(t.TempDir(), "container-logs")
	t.Setenv(EnvLogDir, customDir)
	t.Setenv(EnvLogStdout, "true")

	Init(Config{Level: "info"})
	defer func() {
		_ = Close()
	}()

	if got := Dir(); got != customDir {
		t.Fatalf("PLUMEBOT_LOG_DIR 生效后 Dir()=%q，期望 %q", got, customDir)
	}
	Info("容器日志输出测试")
	if _, err := os.Stat(filepath.Join(customDir, "info.log")); err != nil {
		t.Fatalf("期望 info.log 落盘于 %s: %v", customDir, err)
	}
}
