package toolmiddleware

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/compose"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
)

func recallInput(callID string) *compose.ToolInput {
	return &compose.ToolInput{Name: recallToolName, CallID: callID, Arguments: `{"query":"private-argument"}`}
}

func TestRecallCallLogDiagnosticsAndTruncation(t *testing.T) {
	logs, baseLogger := initToolLogger(t)
	ctx := toolLogContext(baseLogger, "group:42")
	var observed []entity.RecallDiagnostics
	ctx = domain.WithRecallCallObserver(ctx, func(d entity.RecallDiagnostics) { observed = append(observed, d) })
	callLogger := NewToolCallLogger()
	limiter := NewToolOutputLimiter(ToolOutputLimitConfig{PerCallChars: 40})

	tests := []struct {
		name        string
		diagnostics entity.RecallDiagnostics
		hits        int
		partial     bool
		long        bool
		level       string
	}{
		{"hit", entity.RecallDiagnostics{Mode: entity.RecallModeVector, Status: entity.RecallStatusHit, KeywordCandidates: 3, VectorCandidates: 4}, 2, false, true, "info"},
		{"empty", entity.RecallDiagnostics{Mode: entity.RecallModeKeyword, Status: entity.RecallStatusEmpty}, 0, false, false, "info"},
		{"unavailable", entity.RecallDiagnostics{Mode: entity.RecallModeKeyword, Status: entity.RecallStatusUnavailable, Reason: "keyword_error", Issues: []string{"index_unavailable"}}, 0, true, false, "warn"},
		{"fallback", entity.RecallDiagnostics{Mode: entity.RecallModeKeyword, Status: entity.RecallStatusHit, FallbackReason: "embedding_error"}, 1, true, false, "warn"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := callLogger.Invokable(limiter.Invokable(func(ctx context.Context, _ *compose.ToolInput) (*compose.ToolOutput, error) {
				RecordRecallResult(ctx, tc.diagnostics, tc.hits, tc.partial)
				text := "private-result"
				if tc.long {
					text = strings.Repeat("private-result", 10)
				}
				return &compose.ToolOutput{Result: text}, nil
			}))
			out, err := endpoint(ctx, recallInput(tc.name))
			if err != nil {
				t.Fatal(err)
			}
			if tc.long && !strings.Contains(out.Result, truncatedMessage) {
				t.Fatalf("超长结果没有按既有规则截断：%q", out.Result)
			}
			if !tc.long && out.Result != "private-result" {
				t.Fatalf("短结果不应被更改：%q", out.Result)
			}
			entries := toolLogEntries(t, logs, tc.level)
			var entry map[string]any
			for _, e := range entries {
				if e["tool_call_id"] == tc.name {
					if entry != nil {
						t.Fatalf("每次调用仅能记录一行：%v", entries)
					}
					entry = e
				}
			}
			if entry == nil {
				t.Fatalf("缺少 %s 级别的调用日志", tc.level)
			}
			if entry["recall_mode"] != string(tc.diagnostics.Mode) || entry["recall_status"] != string(tc.diagnostics.Status) ||
				entry["hits"] != int64(tc.hits) || entry["partial"] != tc.partial || entry["output_truncated"] != tc.long ||
				entry["keyword_candidates"] != int64(tc.diagnostics.KeywordCandidates) || entry["vector_candidates"] != int64(tc.diagnostics.VectorCandidates) {
				t.Fatalf("召回日志字段不符：%v", entry)
			}
			if tc.diagnostics.Reason != "" && entry["recall_reason"] != tc.diagnostics.Reason ||
				tc.diagnostics.FallbackReason != "" && entry["fallback_reason"] != tc.diagnostics.FallbackReason ||
				len(tc.diagnostics.Issues) != 0 && !strings.Contains(fmt.Sprint(entry["recall_issues"]), tc.diagnostics.Issues[0]) {
				t.Fatalf("召回原因或问题字段不符：%v", entry)
			}
		})
	}
	if len(observed) != len(tests) {
		t.Fatalf("观察者应收到每次终态：%+v", observed)
	}
	assertNoToolPayload(t, logs)
}

func TestRecallCallLogOutputBudgetRejection(t *testing.T) {
	for _, tc := range []struct {
		name       string
		budget     int
		wantErr    bool
		wantLevel  string
		wantResult string
	}{
		{"notice", 40, false, "info", budgetMessage},
		{"no_room", 10, true, "warn", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs, baseLogger := initToolLogger(t)
			ctx := WithToolOutputBudget(toolLogContext(baseLogger, "group:42"), ToolOutputLimitConfig{TotalChars: tc.budget})
			var observed []entity.RecallDiagnostics
			ctx = domain.WithRecallCallObserver(ctx, func(d entity.RecallDiagnostics) { observed = append(observed, d) })
			called := false
			limiter := NewToolOutputLimiter(ToolOutputLimitConfig{PerCallChars: 60})
			endpoint := NewToolCallLogger().Invokable(limiter.Invokable(func(context.Context, *compose.ToolInput) (*compose.ToolOutput, error) {
				called = true
				return &compose.ToolOutput{Result: "private-result"}, nil
			}))
			out, err := endpoint(ctx, recallInput(tc.name))
			if (err != nil) != tc.wantErr || called {
				t.Fatalf("预算拒绝行为改变：called=%v err=%v", called, err)
			}
			if !tc.wantErr && (out == nil || out.Result != tc.wantResult) {
				t.Fatalf("预算提示行为改变：%+v", out)
			}
			entries := toolLogEntries(t, logs, tc.wantLevel)
			assertCallIDsOnce(t, entries, tc.name)
			entry := entries[0]
			if entry["recall_status"] != "skipped" || entry["recall_reason"] != "output_budget_exhausted" || entry["recall_mode"] != "none" || entry["hits"] != int64(0) || entry["output_truncated"] != false {
				t.Fatalf("预算拒绝日志不符：%v", entry)
			}
			if len(observed) != 1 || observed[0].Status != entity.RecallStatusSkipped {
				t.Fatalf("预算拒绝应计入召回终态：%+v", observed)
			}
		})
	}
}

func TestRecallCallLogFailureAndUnknownTool(t *testing.T) {
	logs, baseLogger := initToolLogger(t)
	ctx := toolLogContext(baseLogger, "group:42")
	var observed []entity.RecallDiagnostics
	ctx = domain.WithRecallCallObserver(ctx, func(d entity.RecallDiagnostics) { observed = append(observed, d) })
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"error", errors.New("private-argument")},
		{"cancelled", context.Canceled},
		{"panic", nil},
	} {
		endpoint := NewToolCallLogger().Invokable(func(ctx context.Context, _ *compose.ToolInput) (*compose.ToolOutput, error) {
			// 即使故障前已有诊断，异常终态也不能冒充命中。
			RecordRecallResult(ctx, entity.RecallDiagnostics{Mode: entity.RecallModeVector, Status: entity.RecallStatusHit}, 1, false)
			if tc.name == "panic" {
				panic("private-panic")
			}
			return nil, tc.err
		})
		func() {
			defer func() {
				if r := recover(); (r != nil) != (tc.name == "panic") {
					t.Fatalf("panic 传播行为改变：%v", r)
				}
			}()
			_, err := endpoint(ctx, recallInput(tc.name))
			if !errors.Is(err, tc.err) {
				t.Fatalf("错误没有透传：%v", err)
			}
		}()
	}
	if _, err := HandleUnknownTool(ctx, recallToolName, `{"query":"private-argument"}`); err == nil {
		t.Fatal("未知工具必须维持失败")
	}
	entries := toolLogEntries(t, logs, "warn")
	if len(entries) != 4 || len(observed) != 4 {
		t.Fatalf("每次故障应恰好记录并通知一次：logs=%v observed=%+v", entries, observed)
	}
	for _, entry := range entries {
		if entry["outcome"] == "unknown_tool" {
			if entry["recall_status"] != "skipped" || entry["recall_reason"] != "unknown_tool" {
				t.Fatalf("未知工具应记未执行：%v", entry)
			}
		} else if entry["recall_status"] != "unavailable" {
			t.Fatalf("异常不能冒充命中：%v", entry)
		}
	}
	assertNoToolPayload(t, logs)
}

func TestRecallCallLogParallelCallsAreIsolated(t *testing.T) {
	logs, baseLogger := initToolLogger(t)
	ctx := toolLogContext(baseLogger, "group:42")
	const calls = 24
	var observedMu sync.Mutex
	var observed []entity.RecallDiagnostics
	ctx = domain.WithRecallCallObserver(ctx, func(d entity.RecallDiagnostics) {
		observedMu.Lock()
		observed = append(observed, d)
		observedMu.Unlock()
	})
	ready := make(chan struct{}, calls)
	start := make(chan struct{})
	endpoint := NewToolCallLogger().Invokable(func(ctx context.Context, input *compose.ToolInput) (*compose.ToolOutput, error) {
		var n int
		_, _ = fmt.Sscanf(input.CallID, "call-%d", &n)
		RecordRecallResult(ctx, entity.RecallDiagnostics{Mode: entity.RecallModeKeyword, Status: entity.RecallStatusHit, KeywordCandidates: n}, n, n%2 == 1)
		ready <- struct{}{}
		<-start
		return &compose.ToolOutput{Result: "private-result"}, nil
	})
	var wg sync.WaitGroup
	for i := 0; i < calls; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := endpoint(ctx, recallInput(fmt.Sprintf("call-%d", i))); err != nil {
				t.Errorf("并发调用失败：%v", err)
			}
		}(i)
	}
	for i := 0; i < calls; i++ {
		<-ready
	}
	close(start)
	wg.Wait()
	entries := toolLogEntries(t, logs, "info")
	if len(entries) != calls || len(observed) != calls {
		t.Fatalf("终态数量不符：logs=%d observed=%d", len(entries), len(observed))
	}
	seen := make(map[string]bool)
	for _, entry := range entries {
		id := entry["tool_call_id"].(string)
		var n int
		_, _ = fmt.Sscanf(id, "call-%d", &n)
		if seen[id] || entry["hits"] != int64(n) || entry["keyword_candidates"] != int64(n) || entry["partial"] != (n%2 == 1) {
			t.Fatalf("并发工具调用诊断串线或重复：%v", entry)
		}
		seen[id] = true
	}
	assertNoToolPayload(t, logs)
}
