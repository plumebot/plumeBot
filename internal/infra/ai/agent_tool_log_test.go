package ai

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/components/tool"
	toolutils "github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/ai/toolmiddleware"
	"plumebot/internal/infra/ai/tools"
	"plumebot/internal/service/agent"
	"plumebot/internal/service/event"
	"plumebot/internal/service/memory"
	"plumebot/internal/service/plugin"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
)

func TestZZEinoAgentToolCallLogs(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	baseLogger := zap.New(core)
	t.Cleanup(func() { _ = baseLogger.Sync() })

	var calls atomic.Int32
	params, err := toolutils.GoStruct2ParamsOneOf[echoArgs]()
	if err != nil {
		t.Fatal(err)
	}
	echo := toolutils.NewTool(&schema.ToolInfo{Name: "echo", Desc: "回显", ParamsOneOf: params},
		func(_ context.Context, args echoArgs) (string, error) {
			calls.Add(1)
			return "private-result", nil
		})
	tools := []tool.BaseTool{echo}

	success := &fakeChatModel{script: []*schema.Message{
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "call-success-1", Function: schema.FunctionCall{Name: "echo", Arguments: `{"text":"private-argument"}`}},
			{ID: "call-success-2", Function: schema.FunctionCall{Name: "echo", Arguments: `{"text":"private-argument"}`}},
		}),
		schema.AssistantMessage("已完成", nil),
	}}
	successAgent, err := NewEinoAgent(context.Background(), success, tools, agentCfg(""))
	if err != nil {
		t.Fatal(err)
	}
	if reply, err := successAgent.Generate(agentToolLogContext(baseLogger, "group:42"), []entity.ChatMessage{usrMsg("执行回显")}); err != nil || reply != "已完成" {
		t.Fatalf("正常工具调用失败：reply=%q err=%v", reply, err)
	}

	budget := &fakeChatModel{script: []*schema.Message{
		schema.AssistantMessage("", []schema.ToolCall{{ID: "call-budget", Function: schema.FunctionCall{Name: "echo", Arguments: `{"text":"private-argument"}`}}}),
		schema.AssistantMessage("预算不足", nil),
	}}
	budgetAgent, err := NewEinoAgent(context.Background(), budget, tools, agentCfg(""), toolmiddleware.ToolOutputLimitConfig{PerCallChars: 60, TotalChars: 40})
	if err != nil {
		t.Fatal(err)
	}
	if reply, err := budgetAgent.Generate(agentToolLogContext(baseLogger, "group:42"), []entity.ChatMessage{usrMsg("执行回显")}); err != nil || reply != "预算不足" {
		t.Fatalf("预算提示路径失败：reply=%q err=%v", reply, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("预算拒绝的工具不应执行，正常并行调用应执行 2 次，实际 %d 次", calls.Load())
	}

	unknown := &fakeChatModel{script: []*schema.Message{
		schema.AssistantMessage("", []schema.ToolCall{{ID: "call-unknown", Function: schema.FunctionCall{Name: "missing_tool", Arguments: `{"text":"private-argument"}`}}}),
	}}
	unknownAgent, err := NewEinoAgent(context.Background(), unknown, tools, agentCfg(""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unknownAgent.Generate(agentToolLogContext(baseLogger, "private:7"), []entity.ChatMessage{usrMsg("执行未知工具")}); err == nil {
		t.Fatal("未知工具调用必须继续失败")
	}

	infoLogs := readAgentToolCallLogs(t, logs, "info")
	warnLogs := readAgentToolCallLogs(t, logs, "warn")
	assertAgentToolCallOnce(t, infoLogs, "call-success-1", "group:42", "returned")
	assertAgentToolCallOnce(t, infoLogs, "call-success-2", "group:42", "returned")
	assertAgentToolCallOnce(t, infoLogs, "call-budget", "group:42", "returned")
	assertAgentToolCallOnce(t, warnLogs, "call-unknown", "private:7", "unknown_tool")

	for _, entry := range logs.All() {
		fields := fmt.Sprint(entry.ContextMap())
		if strings.Contains(entry.Message+fields, "private-argument") || strings.Contains(entry.Message+fields, "private-result") {
			t.Fatalf("工具参数或结果正文进入日志：%s %s", entry.Message, fields)
		}
	}
}

func agentToolLogContext(l *zap.Logger, traceID string) context.Context {
	return logger.WithLogger(context.Background(), l.With(zap.String("trace_id", traceID)))
}

func readAgentToolCallLogs(t *testing.T, logs *observer.ObservedLogs, level string) []map[string]any {
	t.Helper()
	var entries []map[string]any
	for _, entry := range logs.All() {
		if entry.Message == "AI工具调用" && entry.Level.String() == level {
			entries = append(entries, entry.ContextMap())
		}
	}
	return entries
}

func assertAgentToolCallOnce(t *testing.T, logs []map[string]any, callID, traceID, outcome string) {
	t.Helper()
	count := 0
	for _, entry := range logs {
		if entry["tool_call_id"] != callID {
			continue
		}
		count++
		if entry["trace_id"] != traceID || entry["outcome"] != outcome {
			t.Errorf("工具调用日志字段不符：%v", entry)
		}
	}
	if count != 1 {
		t.Fatalf("call_id %q 应有 1 条工具调用日志，实际 %d 条：%v", callID, count, logs)
	}
}

type recallLogIntegrationStore struct{ domain.Storage }

func (recallLogIntegrationStore) SaveMessage(context.Context, string, entity.Message) error {
	return nil
}
func (recallLogIntegrationStore) GetGroupProfile(context.Context, string) (*entity.GroupProfile, error) {
	return nil, entity.ErrNotFound
}
func (recallLogIntegrationStore) GetPersonaByAgent(context.Context, string) (*entity.Persona, error) {
	return nil, entity.ErrNotFound
}
func (recallLogIntegrationStore) ListConfirmedJargon(context.Context, string) ([]string, error) {
	return nil, nil
}
func (recallLogIntegrationStore) ListMemberFacts(context.Context, string, string) ([]string, error) {
	return nil, nil
}
func (recallLogIntegrationStore) ListSummaries(context.Context, string, int) ([]entity.Summary, error) {
	return nil, nil
}
func (recallLogIntegrationStore) UpsertChatGroupMeta(context.Context, string, string, int64) error {
	return nil
}
func (recallLogIntegrationStore) UpsertChatMemberMeta(context.Context, string, string, string, int64) error {
	return nil
}

type recallLogIntegrationControl struct{}

func (recallLogIntegrationControl) ShouldReply(context.Context, entity.Message) (entity.Decision, error) {
	return entity.Decision{Reply: true}, nil
}
func (recallLogIntegrationControl) OnReplied(context.Context, entity.Message) error { return nil }

type recallLogIntegrationSender struct{}

func (recallLogIntegrationSender) Send(context.Context, entity.Reply) error { return nil }

type recallLogIntegrationRecaller struct{}

func (recallLogIntegrationRecaller) Recall(_ context.Context, _ entity.Session, query entity.RecallQuery) (entity.RecallResult, error) {
	if query.Text == "private-query-fail" {
		return entity.RecallResult{Diagnostics: entity.RecallDiagnostics{
			Mode: entity.RecallModeKeyword, Status: entity.RecallStatusUnavailable,
			Reason: "keyword_error", FallbackReason: "embedding_error",
		}}, errors.New("private-error")
	}
	return entity.RecallResult{
		Items: []entity.RecallItem{{Text: "private-history"}},
		Diagnostics: entity.RecallDiagnostics{
			Mode: entity.RecallModeVector, Status: entity.RecallStatusHit,
			VectorCandidates: 2,
		},
	}, nil
}

// 禁用 recall_memory 时，Eino 的未知工具分支也要通知同一轮观察者。
func TestEinoUnknownRecallNotifiesTurnObserver(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	baseLogger := zap.New(core)
	t.Cleanup(func() { _ = baseLogger.Sync() })
	params, err := toolutils.GoStruct2ParamsOneOf[echoArgs]()
	if err != nil {
		t.Fatal(err)
	}
	echo := toolutils.NewTool(&schema.ToolInfo{Name: "echo", Desc: "回显", ParamsOneOf: params}, func(context.Context, echoArgs) (string, error) {
		return "ok", nil
	})
	model := &fakeChatModel{script: []*schema.Message{schema.AssistantMessage("", []schema.ToolCall{{
		ID: "unknown-recall", Function: schema.FunctionCall{Name: "recall_memory", Arguments: `{"query":"private-query"}`},
	}})}}
	einoAgent, err := NewEinoAgent(context.Background(), model, []tool.BaseTool{echo}, agentCfg(""))
	if err != nil {
		t.Fatal(err)
	}
	var observed []entity.RecallDiagnostics
	ctx := domain.WithRecallCallObserver(agentToolLogContext(baseLogger, "group:42"), func(d entity.RecallDiagnostics) { observed = append(observed, d) })
	if _, err := einoAgent.Generate(ctx, []entity.ChatMessage{usrMsg("测试")}); err == nil {
		t.Fatal("未知工具必须仍然返回错误")
	}
	if len(observed) != 1 || observed[0].Status != entity.RecallStatusSkipped || observed[0].Reason != "unknown_tool" {
		t.Fatalf("未知召回应恰好通知一次未执行：%+v", observed)
	}
	entries := readAgentToolCallLogs(t, logs, "warn")
	assertAgentToolCallOnce(t, entries, "unknown-recall", "group:42", "unknown_tool")
	if entries[0]["recall_status"] != "skipped" || entries[0]["recall_reason"] != "unknown_tool" {
		t.Fatalf("未知召回日志不符：%v", entries)
	}
}

// 两轮共用会话 trace_id，只有首轮调用召回；验证真实工具日志和各自结局的关联及统计。
func TestEinoRecallToolAndMessageOutcomeShareTurnID(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	baseLogger := zap.New(core).With(logger.S("trace_id", "group:g1"))
	t.Cleanup(func() { _ = baseLogger.Sync() })
	model := &fakeChatModel{script: []*schema.Message{
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "recall-hit", Function: schema.FunctionCall{Name: "recall_memory", Arguments: `{"query":"private-query-hit","max_chars":20}`}},
			{ID: "recall-fail", Function: schema.FunctionCall{Name: "recall_memory", Arguments: `{"query":"private-query-fail"}`}},
		}),
		schema.AssistantMessage("第一轮已回复", nil),
		schema.AssistantMessage("第二轮无需召回", nil),
	}}
	einoAgent, err := NewEinoAgent(context.Background(), model, []tool.BaseTool{tools.NewRecallTool(recallLogIntegrationRecaller{}).Tool()}, agentCfg(""))
	if err != nil {
		t.Fatal(err)
	}
	svc := event.NewEventService(
		agent.NewAgentService(einoAgent),
		memory.NewMemoryService(memory.NewWindow(), recallLogIntegrationStore{}, nil, memory.BuilderConfig{}),
		plugin.NewPluginService(nil), recallLogIntegrationControl{}, config.MiddlewareConfig{}, "bot", "bot",
	)
	ctx := logger.WithLogger(domain.WithSender(context.Background(), recallLogIntegrationSender{}), baseLogger)
	for _, id := range []string{"turn-one", "turn-two"} {
		msg := entity.Message{MessageID: id, GroupID: "g1", UserID: "u1", MessageType: "group", Parts: []entity.ContentPart{{Type: entity.PartTypeText, Text: "普通消息"}}}
		if err := svc.HandleMessage(ctx, msg); err != nil {
			t.Fatal(err)
		}
	}
	outcomes := logs.FilterMessage("消息结局").All()
	if len(outcomes) != 2 {
		t.Fatalf("两轮应各有一条结局：%v", outcomes)
	}
	first, second := outcomes[0].ContextMap(), outcomes[1].ContextMap()
	firstTurn, secondTurn := first["turn_id"], second["turn_id"]
	if firstTurn == nil || firstTurn == "" || secondTurn == nil || secondTurn == "" || firstTurn == secondTurn || first["trace_id"] != "group:g1" || second["trace_id"] != "group:g1" {
		t.Fatalf("同会话两轮的 trace_id/turn_id 不符：%v / %v", first, second)
	}
	if first["outcome"] != "agent_replied" || outcomes[0].Level != zapcore.InfoLevel || first["recall_calls"] != int64(2) || first["recall_hit_calls"] != int64(1) || first["recall_failed_calls"] != int64(1) || first["recall_fallback_calls"] != int64(1) {
		t.Fatalf("成功回复但工具失败时，首轮结局应保留 Info 和失败计数：%v", first)
	}
	if second["outcome"] != "agent_replied" || second["recall_calls"] != int64(0) || second["recall_failed_calls"] != int64(0) || second["recall_fallback_calls"] != int64(0) {
		t.Fatalf("无工具调用的第二轮不应继承首轮统计：%v", second)
	}
	calls := logs.FilterMessage("AI工具调用").All()
	if len(calls) != 2 {
		t.Fatalf("首轮两次召回应各有一条工具日志：%v", calls)
	}
	for _, call := range calls {
		fields := call.ContextMap()
		if fields["turn_id"] != firstTurn || fields["trace_id"] != "group:g1" {
			t.Fatalf("工具与结局未关联到同一轮：%v / %v", fields, first)
		}
		if fields["tool_call_id"] == "recall-hit" && (call.Level != zapcore.InfoLevel || fields["recall_status"] != "hit" || fields["hits"] != int64(1) || fields["output_truncated"] != true) {
			t.Fatalf("截断前的真实命中数及输出截断状态未记录：%v", fields)
		}
		if fields["tool_call_id"] == "recall-fail" && (call.Level != zapcore.WarnLevel || fields["recall_status"] != "unavailable") {
			t.Fatalf("召回故障必须独立记录 Warn：%v", fields)
		}
	}
	for _, entry := range calls {
		fields := fmt.Sprint(entry.ContextMap())
		for _, secret := range []string{"private-query", "private-error", "private-history"} {
			if strings.Contains(fields, secret) {
				t.Fatalf("工具日志泄漏正文：%v", fields)
			}
		}
	}
}
