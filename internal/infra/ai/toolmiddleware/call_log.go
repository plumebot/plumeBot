package toolmiddleware

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cloudwego/eino/compose"
	"go.uber.org/zap"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

const recallToolName = "recall_memory"

type recallCallContextKey struct{}

// recallCallLog 只随单次工具调用的 ctx 传递，不共享同轮其他工具调用的状态。
type recallCallLog struct {
	mu              sync.Mutex
	diagnostics     entity.RecallDiagnostics
	hits            int
	partial         bool
	outputTruncated bool
}

// RecordRecallResult 将召回服务的安全诊断和计数交给当前调用的日志中间件。
// 不保存查询、错误或结果正文；若调用不经过日志中间件则无操作。
func RecordRecallResult(ctx context.Context, diagnostics entity.RecallDiagnostics, hits int, partial bool) {
	if call, ok := ctx.Value(recallCallContextKey{}).(*recallCallLog); ok {
		call.mu.Lock()
		call.diagnostics = diagnostics
		call.hits = hits
		call.partial = partial
		call.mu.Unlock()
	}
}

func recordRecallTruncation(ctx context.Context, truncated bool) {
	if call, ok := ctx.Value(recallCallContextKey{}).(*recallCallLog); ok {
		call.mu.Lock()
		call.outputTruncated = truncated
		call.mu.Unlock()
	}
}

// NewToolCallLogger 创建工具调用终态日志中间件。
func NewToolCallLogger() compose.ToolMiddleware {
	return compose.ToolMiddleware{
		Invokable: func(next compose.InvokableToolEndpoint) compose.InvokableToolEndpoint {
			return func(ctx context.Context, input *compose.ToolInput) (*compose.ToolOutput, error) {
				return withCallLog(ctx, input, func(callCtx context.Context) (*compose.ToolOutput, error) {
					return next(callCtx, input)
				})
			}
		},
		Streamable: func(next compose.StreamableToolEndpoint) compose.StreamableToolEndpoint {
			return func(ctx context.Context, input *compose.ToolInput) (*compose.StreamToolOutput, error) {
				return withCallLog(ctx, input, func(callCtx context.Context) (*compose.StreamToolOutput, error) {
					return next(callCtx, input)
				})
			}
		},
		EnhancedInvokable: func(next compose.EnhancedInvokableToolEndpoint) compose.EnhancedInvokableToolEndpoint {
			return func(ctx context.Context, input *compose.ToolInput) (*compose.EnhancedInvokableToolOutput, error) {
				return withCallLog(ctx, input, func(callCtx context.Context) (*compose.EnhancedInvokableToolOutput, error) {
					return next(callCtx, input)
				})
			}
		},
		EnhancedStreamable: func(next compose.EnhancedStreamableToolEndpoint) compose.EnhancedStreamableToolEndpoint {
			return func(ctx context.Context, input *compose.ToolInput) (*compose.EnhancedStreamableToolOutput, error) {
				return withCallLog(ctx, input, func(callCtx context.Context) (*compose.EnhancedStreamableToolOutput, error) {
					return next(callCtx, input)
				})
			}
		},
	}
}

func withCallLog[T any](ctx context.Context, input *compose.ToolInput, next func(context.Context) (T, error)) (output T, err error) {
	started := time.Now()
	var recall *recallCallLog
	if input.Name == recallToolName {
		recall = &recallCallLog{}
		ctx = context.WithValue(ctx, recallCallContextKey{}, recall)
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			logToolCall(ctx, input.Name, input.CallID, started, "panic", recall)
			panic(recovered)
		}

		outcome := "returned"
		if err != nil {
			outcome = "error"
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				outcome = "cancelled"
			}
		}
		logToolCall(ctx, input.Name, input.CallID, started, outcome, recall)
	}()
	return next(ctx)
}

func logToolCall(ctx context.Context, name, callID string, started time.Time, outcome string, recall *recallCallLog) {
	fields := []zap.Field{
		logger.S("tool_name", name),
		logger.S("tool_call_id", callID),
		logger.S("outcome", outcome),
		logger.I64("latency_ms", time.Since(started).Milliseconds()),
	}

	warn := outcome != "returned"
	if recall != nil {
		recall.mu.Lock()
		diagnostics := recall.diagnostics
		hits, partial, truncated := recall.hits, recall.partial, recall.outputTruncated
		recall.mu.Unlock()

		if diagnostics.Mode == "" {
			diagnostics.Mode = entity.RecallModeNone
		}
		// 预算拒绝即使无法放下提示、返回 endpoint error，也确实没有执行检索。
		budgetSkipped := diagnostics.Status == entity.RecallStatusSkipped && diagnostics.Reason == "output_budget_exhausted"
		if outcome != "returned" && outcome != "unknown_tool" && !budgetSkipped {
			if diagnostics.Status != entity.RecallStatusUnavailable || diagnostics.Reason == "" {
				diagnostics.Reason = "tool_" + outcome
			}
			diagnostics.Status = entity.RecallStatusUnavailable
		}
		if diagnostics.Status == "" {
			diagnostics.Status = entity.RecallStatusUnavailable
			if diagnostics.Reason == "" {
				diagnostics.Reason = "diagnostics_unavailable"
			}
		}
		fields = append(fields,
			logger.S("recall_mode", string(diagnostics.Mode)),
			logger.S("recall_status", string(diagnostics.Status)),
			logger.I("keyword_candidates", diagnostics.KeywordCandidates),
			logger.I("vector_candidates", diagnostics.VectorCandidates),
			logger.I("hits", hits),
			logger.B("partial", partial),
			logger.B("output_truncated", truncated),
		)
		if diagnostics.IndexGeneration > 0 {
			fields = append(fields, logger.I("index_generation", diagnostics.IndexGeneration))
		}
		if diagnostics.Reason != "" {
			fields = append(fields, logger.S("recall_reason", diagnostics.Reason))
		}
		if diagnostics.FallbackReason != "" {
			fields = append(fields, logger.S("fallback_reason", diagnostics.FallbackReason))
		}
		if len(diagnostics.Issues) > 0 {
			fields = append(fields, zap.Strings("recall_issues", diagnostics.Issues))
		}
		warn = warn || diagnostics.Status == entity.RecallStatusUnavailable || diagnostics.FallbackReason != ""
		if observer, ok := domain.RecallCallObserverFrom(ctx); ok {
			observer(diagnostics)
		}
	}

	l := logger.From(ctx)
	if !warn {
		l.Info("AI工具调用", fields...)
		return
	}
	l.Warn("AI工具调用", fields...)
}

// HandleUnknownTool 记录模型请求的未知工具，并保持调用失败。
func HandleUnknownTool(ctx context.Context, name, _ string) (string, error) {
	started := time.Now()
	err := fmt.Errorf("tool %s not found in toolsNode indexes", name)
	var recall *recallCallLog
	if name == recallToolName {
		recall = &recallCallLog{diagnostics: entity.RecallDiagnostics{
			Mode: entity.RecallModeNone, Status: entity.RecallStatusSkipped, Reason: "unknown_tool",
		}}
	}
	logToolCall(ctx, name, compose.GetToolCallID(ctx), started, "unknown_tool", recall)
	return "", err
}
