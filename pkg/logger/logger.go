// Package logger 提供基于 zap 的分级分文件日志能力。
package logger

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gopkg.in/natefinch/lumberjack.v2"
)

// Config 定义日志初始化参数，零值字段采用默认值。
type Config struct {
	Level      string
	Dir        string
	MaxSize    int // MB
	MaxBackups int
	MaxAge     int // 天
}

var zl *zap.Logger

var levelAtom zap.AtomicLevel

var (
	mu        sync.RWMutex
	inited    bool
	activeCfg Config
	closers   []io.Closer
	ginLogger *lumberjack.Logger
)

const (
	EnvLogDir    = "PLUMEBOT_LOG_DIR"
	EnvLogStdout = "PLUMEBOT_LOG_STDOUT"

	defaultDirRel = ".plumebot/logs"
)

// Init 初始化全局 logger，并按日志级别分别写入独立文件。
func Init(cfg Config) {
	cfg = withDefaults(cfg)
	if err := os.MkdirAll(cfg.Dir, 0755); err != nil {
		return
	}

	globalLevel := parseLevel(cfg.Level)
	atom := zap.NewAtomicLevelAt(globalLevel)
	encoder := zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig())

	var newClosers []io.Closer
	addLevelCore := func(name string, lvl zapcore.Level, coreAtom zap.AtomicLevel) zapcore.Core {
		core, lj := newLevelCore(encoder, cfg, name, lvl, coreAtom)
		newClosers = append(newClosers, lj)
		return core
	}

	cores := []zapcore.Core{
		addLevelCore("debug", zapcore.DebugLevel, atom),
		addLevelCore("info", zapcore.InfoLevel, atom),
		addLevelCore("warn", zapcore.WarnLevel, atom),
		addLevelCore("error", zapcore.ErrorLevel, atom),
		// fatal 级别不受 log.level 门控限制，确保致命错误始终落盘。
		addLevelCore("fatal", zapcore.FatalLevel, zap.NewAtomicLevelAt(zapcore.FatalLevel)),
	}
	if enabled, err := strconv.ParseBool(strings.TrimSpace(os.Getenv(EnvLogStdout))); err == nil && enabled {
		cores = append(cores, zapcore.NewCore(encoder, zapcore.Lock(os.Stdout), atom))
	}

	tee := zapcore.NewTee(cores...)
	newZL := zap.New(tee, zap.AddCaller(), zap.AddStacktrace(zapcore.ErrorLevel))

	mu.Lock()
	oldClosers := closers
	activeCfg = cfg
	inited = true
	ginLogger = nil
	closers = newClosers
	levelAtom = atom
	zl = newZL
	mu.Unlock()

	for _, c := range oldClosers {
		_ = c.Close()
	}
}

// SetLevel 动态调整全局日志级别，无效值回退为 info。
func SetLevel(level string) {
	if zl == nil {
		return
	}
	levelAtom.SetLevel(parseLevel(level))
}

func withDefaults(cfg Config) Config {
	if cfg.Dir == "" {
		if envDir := strings.TrimSpace(os.Getenv(EnvLogDir)); envDir != "" {
			cfg.Dir = envDir
		} else {
			home, err := os.UserHomeDir()
			if err != nil {
				home = "."
			}
			cfg.Dir = filepath.Join(home, defaultDirRel)
		}
	}
	if cfg.MaxSize <= 0 {
		cfg.MaxSize = 10
	}
	if cfg.MaxBackups <= 0 {
		cfg.MaxBackups = 5
	}
	if cfg.MaxAge <= 0 {
		cfg.MaxAge = 30
	}
	return cfg
}

// GinAccessWriter 返回 gin 访问日志写入器，目录不可写时静默丢弃。
func GinAccessWriter() io.Writer {
	return ginAccessProxy{}
}

type ginAccessProxy struct{}

func (ginAccessProxy) Write(p []byte) (int, error) {
	mu.Lock()
	w := ginLogger
	if w == nil {
		cfg := withDefaults(Config{})
		if inited {
			cfg = activeCfg
		}
		if err := os.MkdirAll(cfg.Dir, 0755); err != nil {
			mu.Unlock()
			return len(p), nil
		}
		w = &lumberjack.Logger{
			Filename:   filepath.Join(cfg.Dir, "gin.log"),
			MaxSize:    cfg.MaxSize,
			MaxBackups: cfg.MaxBackups,
			MaxAge:     cfg.MaxAge,
			Compress:   false,
		}
		ginLogger = w
		closers = append(closers, w)
	}
	mu.Unlock()
	return w.Write(p)
}

func newLevelCore(encoder zapcore.Encoder, cfg Config, name string, lvl zapcore.Level, atom zap.AtomicLevel) (zapcore.Core, *lumberjack.Logger) {
	lj := &lumberjack.Logger{
		Filename:   filepath.Join(cfg.Dir, name+".log"),
		MaxSize:    cfg.MaxSize,
		MaxBackups: cfg.MaxBackups,
		MaxAge:     cfg.MaxAge,
		Compress:   false,
	}
	writer := zapcore.AddSync(lj)
	return zapcore.NewCore(encoder, writer, &levelGate{level: lvl, atom: atom}), lj
}

type levelGate struct {
	level zapcore.Level
	atom  zap.AtomicLevel
}

func (g *levelGate) Enabled(lvl zapcore.Level) bool {
	return lvl == g.level && g.atom.Enabled(lvl)
}

func parseLevel(s string) zapcore.Level {
	switch s {
	case "debug":
		return zapcore.DebugLevel
	case "info":
		return zapcore.InfoLevel
	case "warn":
		return zapcore.WarnLevel
	case "error":
		return zapcore.ErrorLevel
	default:
		return zapcore.InfoLevel
	}
}

// Sync 刷新日志缓冲区。
func Sync() {
	if zl != nil {
		zl.Sync()
	}
}

// Close 刷新并关闭所有已打开的日志文件句柄，并重置初始化状态。
func Close() error {
	if zl != nil {
		_ = zl.Sync()
	}

	mu.Lock()
	toClose := closers
	closers = nil
	ginLogger = nil
	inited = false
	activeCfg = Config{}
	zl = nil
	mu.Unlock()

	var errs []error
	for _, c := range toClose {
		if c != nil {
			if err := c.Close(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func L() *zap.Logger {
	return zl
}

// Dir 返回当前生效的日志目录。
func Dir() string {
	mu.RLock()
	if inited && activeCfg.Dir != "" {
		dir := activeCfg.Dir
		mu.RUnlock()
		return dir
	}
	mu.RUnlock()
	return withDefaults(Config{}).Dir
}

type ctxKey struct{}

// Context 将附带指定字段的派生 logger 注入上下文。
func Context(ctx context.Context, fields ...zap.Field) context.Context {
	return context.WithValue(ctx, ctxKey{}, derived(fields...))
}

func WithLogger(ctx context.Context, l *zap.Logger) context.Context {
	return context.WithValue(ctx, ctxKey{}, l)
}

// From 从上下文读取 logger，缺失时依次回退全局 logger 与 no-op logger。
func From(ctx context.Context) *zap.Logger {
	if l, ok := ctx.Value(ctxKey{}).(*zap.Logger); ok && l != nil {
		return l
	}
	if zl != nil {
		return zl
	}
	return zap.NewNop()
}

func derived(fields ...zap.Field) *zap.Logger {
	base := zl
	if base == nil {
		base = zap.NewNop()
	}
	if len(fields) == 0 {
		return base
	}
	return base.With(fields...)
}

func Debug(msg string, fields ...zap.Field) {
	if zl == nil {
		return
	}
	zl.Debug(msg, fields...)
}

func Info(msg string, fields ...zap.Field) {
	if zl == nil {
		return
	}
	zl.Info(msg, fields...)
}

func Warn(msg string, fields ...zap.Field) {
	if zl == nil {
		return
	}
	zl.Warn(msg, fields...)
}

func Error(msg string, fields ...zap.Field) {
	if zl == nil {
		return
	}
	zl.Error(msg, fields...)
}

// Fatal 记录致命错误并退出进程，未初始化时回退输出到 stderr。
func Fatal(msg string, fields ...zap.Field) {
	if zl == nil {
		var sb strings.Builder
		sb.WriteString("[fatal] ")
		sb.WriteString(msg)
		for _, f := range fields {
			sb.WriteString(" ")
			sb.WriteString(f.Key)
			sb.WriteString("=")
			sb.WriteString(fieldValue(f))
		}
		fmt.Fprintln(os.Stderr, sb.String())
		os.Exit(1)
	}
	zl.Fatal(msg, fields...)
}

func fieldValue(f zap.Field) string {
	switch f.Type {
	case zapcore.StringType:
		return f.String
	case zapcore.Int64Type:
		return strconv.FormatInt(f.Integer, 10)
	case zapcore.Int32Type:
		return strconv.Itoa(int(f.Integer))
	case zapcore.BoolType:
		return strconv.FormatBool(f.Integer != 0)
	case zapcore.ErrorType, zapcore.StringerType, zapcore.ReflectType, zapcore.ObjectMarshalerType, zapcore.NamespaceType:
		if f.Interface != nil {
			return fmt.Sprint(f.Interface)
		}
	}
	return "<unknown>"
}

func S(k, v string) zap.Field { return zap.String(k, v) }

func I(k string, v int) zap.Field { return zap.Int(k, v) }

func I64(k string, v int64) zap.Field { return zap.Int64(k, v) }

func F64(k string, v float64) zap.Field { return zap.Float64(k, v) }

func B(k string, v bool) zap.Field { return zap.Bool(k, v) }

func Err(v error) zap.Field { return zap.Error(v) }

func Any(k string, v interface{}) zap.Field { return zap.Any(k, v) }
