package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/ai/toolmiddleware"
	"plumebot/pkg/logger"
)

func TestRecallToolLogValidationAndServiceDiagnostics(t *testing.T) {
	failure := errors.New("private-error")
	tests := []struct {
		name       string
		args       string
		noSession  bool
		noService  bool
		result     entity.RecallResult
		err        error
		status     string
		reason     string
		mode       string
		level      zapcore.Level
		wantText   string
		wantCalled bool
	}{
		{name: "empty_query", args: `{}`, status: "skipped", reason: "empty_query", mode: "none", level: zapcore.InfoLevel, wantText: "query 不能为空"},
		{name: "long_query", args: `{"query":"` + strings.Repeat("x", 257) + `"}`, status: "skipped", reason: "query_too_long", mode: "none", level: zapcore.InfoLevel, wantText: "超过 256"},
		{name: "from", args: `{"query":"private-query","from_time":"invalid"}`, status: "skipped", reason: "invalid_from_time", mode: "none", level: zapcore.InfoLevel, wantText: "RFC3339"},
		{name: "to", args: `{"query":"private-query","to_time":"invalid"}`, status: "skipped", reason: "invalid_to_time", mode: "none", level: zapcore.InfoLevel, wantText: "RFC3339"},
		{name: "range", args: `{"query":"private-query","from_time":"2026-06-02T00:00:00Z","to_time":"2026-06-01T00:00:00Z"}`, status: "skipped", reason: "invalid_time_range", mode: "none", level: zapcore.InfoLevel, wantText: "必须早于"},
		{name: "limits", args: `{"query":"private-query","limit":-1}`, status: "skipped", reason: "invalid_limits", mode: "none", level: zapcore.InfoLevel, wantText: "不得为负数"},
		{name: "similarity", args: `{"query":"private-query","min_similarity":1.1}`, status: "skipped", reason: "invalid_min_similarity", mode: "none", level: zapcore.InfoLevel, wantText: "必须在"},
		{name: "no_identity", args: `{"query":"private-query"}`, noSession: true, status: "skipped", reason: "missing_session", mode: "none", level: zapcore.InfoLevel, wantText: "缺少当前会话身份"},
		{name: "no_service", args: `{"query":"private-query"}`, noService: true, status: "unavailable", reason: "service_not_configured", mode: "none", level: zapcore.WarnLevel, wantText: "召回服务未配置"},
		{name: "error_with_diagnostics", args: `{"query":"private-query"}`, result: entity.RecallResult{Diagnostics: entity.RecallDiagnostics{Mode: entity.RecallModeVector, Status: entity.RecallStatusUnavailable, Reason: "vector_search_failed", VectorCandidates: 4, Issues: []string{"indexing"}}}, err: failure, status: "unavailable", reason: "vector_search_failed", mode: "vector", level: zapcore.WarnLevel, wantText: "历史召回暂不可用", wantCalled: true},
		{name: "index_not_ready", args: `{"query":"private-query"}`, result: entity.RecallResult{Partial: true, Diagnostics: entity.RecallDiagnostics{Mode: entity.RecallModeVector, Status: entity.RecallStatusUnavailable, Reason: "index_not_ready", Issues: []string{"indexing"}}}, err: failure, status: "unavailable", reason: "index_not_ready", mode: "vector", level: zapcore.WarnLevel, wantText: "向量索引尚未就绪", wantCalled: true},
		{name: "unavailable_without_error", args: `{"query":"private-query"}`, result: entity.RecallResult{Diagnostics: entity.RecallDiagnostics{Mode: entity.RecallModeVector, Status: entity.RecallStatusUnavailable, Reason: "index_not_ready"}}, status: "unavailable", reason: "index_not_ready", mode: "vector", level: zapcore.WarnLevel, wantText: "向量索引尚未就绪", wantCalled: true},
		{name: "service_rejected", args: `{"query":"private-query"}`, result: entity.RecallResult{Diagnostics: entity.RecallDiagnostics{Mode: entity.RecallModeNone, Status: entity.RecallStatusSkipped, Reason: "session_incomplete"}}, err: failure, status: "skipped", reason: "session_incomplete", mode: "none", level: zapcore.InfoLevel, wantText: "历史召回暂不可用", wantCalled: true},
		{name: "error_without_diagnostics", args: `{"query":"private-query"}`, err: failure, status: "unavailable", reason: "recall_error", mode: "none", level: zapcore.WarnLevel, wantText: "历史召回暂不可用", wantCalled: true},
		{name: "empty_without_diagnostics", args: `{"query":"private-query"}`, status: "empty", mode: "none", level: zapcore.InfoLevel, wantText: "没有找到可靠的历史证据", wantCalled: true},
		{name: "hit", args: `{"query":"private-query"}`, result: entity.RecallResult{Items: []entity.RecallItem{{Text: "private-history"}}, Partial: true, Diagnostics: entity.RecallDiagnostics{Mode: entity.RecallModeKeyword, Status: entity.RecallStatusHit, KeywordCandidates: 2}}, status: "hit", mode: "keyword", level: zapcore.InfoLevel, wantText: "private-history", wantCalled: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			core, logs := observer.New(zapcore.DebugLevel)
			baseLogger := zap.New(core)
			defer baseLogger.Sync()
			ctx := logger.WithLogger(context.Background(), baseLogger)
			if !tc.noSession {
				ctx = entity.WithSession(ctx, entity.Session{UserID: "123"})
			}
			var observations []entity.RecallDiagnostics
			ctx = domain.WithRecallCallObserver(ctx, func(d entity.RecallDiagnostics) { observations = append(observations, d) })
			stub := &recallStub{result: tc.result, err: tc.err}
			var recaller domain.MemoryRecaller = stub
			if tc.noService {
				recaller = nil
			}
			invokable := NewRecallTool(recaller).Tool().(tool.InvokableTool)
			endpoint := toolmiddleware.NewToolCallLogger().Invokable(func(ctx context.Context, input *compose.ToolInput) (*compose.ToolOutput, error) {
				result, err := invokable.InvokableRun(ctx, input.Arguments)
				return &compose.ToolOutput{Result: result}, err
			})
			out, err := endpoint(ctx, &compose.ToolInput{Name: "recall_memory", CallID: tc.name, Arguments: tc.args})
			if err != nil || out == nil || !strings.Contains(out.Result, tc.wantText) || stub.called != tc.wantCalled {
				t.Fatalf("工具结果不符：out=%+v err=%v called=%v", out, err, stub.called)
			}
			if strings.Contains(out.Result, "private-error") {
				t.Fatalf("工具结果不得泄露内部错误：%q", out.Result)
			}
			entries := logs.FilterMessage("AI工具调用").All()
			if len(entries) != 1 || entries[0].Level != tc.level || len(observations) != 1 {
				t.Fatalf("每次调用应有一条指定级别终态：logs=%v observations=%+v", entries, observations)
			}
			fields := entries[0].ContextMap()
			if fields["recall_status"] != tc.status || fields["recall_mode"] != tc.mode || tc.reason != "" && fields["recall_reason"] != tc.reason {
				t.Fatalf("召回诊断字段不符：%v", fields)
			}
			if tc.name == "error_with_diagnostics" && (fields["keyword_candidates"] != int64(0) || fields["vector_candidates"] != int64(4) || !strings.Contains(fmt.Sprint(fields["recall_issues"]), "indexing")) {
				t.Fatalf("服务的错误诊断未保留：%v", fields)
			}
			if tc.name == "hit" && (fields["hits"] != int64(1) || fields["partial"] != true) {
				t.Fatalf("结果计数或 partial 未记录：%v", fields)
			}
			text := fmt.Sprint(fields)
			for _, secret := range []string{"private-query", "private-error", "private-history"} {
				if strings.Contains(text, secret) {
					t.Fatalf("日志泄漏查询、错误或召回正文 %q：%s", secret, text)
				}
			}
		})
	}
}

func TestRecallToolLogMalformedArguments(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	ctx := logger.WithLogger(context.Background(), zap.New(core))
	invokable := NewRecallTool(&recallStub{}).Tool().(tool.InvokableTool)
	endpoint := toolmiddleware.NewToolCallLogger().Invokable(func(ctx context.Context, input *compose.ToolInput) (*compose.ToolOutput, error) {
		result, err := invokable.InvokableRun(ctx, input.Arguments)
		return &compose.ToolOutput{Result: result}, err
	})
	if _, err := endpoint(ctx, &compose.ToolInput{Name: "recall_memory", CallID: "bad-json", Arguments: `{"query":"private-query"`}); err == nil {
		t.Fatal("非法 JSON 必须仍返回解析错误")
	}
	entries := logs.FilterMessage("AI工具调用").All()
	if len(entries) != 1 || entries[0].Level != zapcore.WarnLevel {
		t.Fatalf("非法参数应有一条 Warn：%v", entries)
	}
	fields := entries[0].ContextMap()
	if fields["outcome"] != "error" || fields["recall_status"] != "unavailable" || fields["recall_mode"] != "none" || strings.Contains(fmt.Sprint(fields), "private-query") {
		t.Fatalf("解析失败不可冒充命中或泄漏参数：%v", fields)
	}
}
