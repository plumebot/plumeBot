package event

import (
	"context"
	"errors"
	"sync"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/service/agent"
	"plumebot/pkg/logger"
)

type recallObservingAgent struct {
	diagnostics []entity.RecallDiagnostics
	reply       string
	err         error
}

func (a *recallObservingAgent) Generate(ctx context.Context, _ []entity.ChatMessage) (string, error) {
	if observe, ok := domain.RecallCallObserverFrom(ctx); ok {
		var wg sync.WaitGroup
		for _, d := range a.diagnostics {
			wg.Add(1)
			go func(d entity.RecallDiagnostics) {
				defer wg.Done()
				observe(d)
			}(d)
		}
		wg.Wait()
	}
	return a.reply, a.err
}

func TestAgentOutcomesIncludeRecallCounts(t *testing.T) {
	diagnostics := []entity.RecallDiagnostics{
		{Status: entity.RecallStatusHit},
		{Status: entity.RecallStatusEmpty},
		{Status: entity.RecallStatusSkipped},
		{Status: entity.RecallStatusUnavailable, FallbackReason: "embedding_error"},
	}
	for _, tc := range []struct {
		name     string
		reply    string
		agentErr error
		sendErr  error
		count    int64
		outcome  string
		level    zapcore.Level
	}{
		{name: "replied", reply: "ok", count: 4, outcome: "agent_replied", level: zapcore.InfoLevel},
		{name: "empty_reply", count: 4, outcome: "empty_reply", level: zapcore.InfoLevel},
		{name: "agent_fail", agentErr: errors.New("agent failed"), count: 4, outcome: "agent_fail", level: zapcore.WarnLevel},
		{name: "send_fail", reply: "ok", sendErr: errors.New("send failed"), count: 4, outcome: "send_fail", level: zapcore.WarnLevel},
		{name: "no_recall", reply: "ok", outcome: "agent_replied", level: zapcore.InfoLevel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTailFixture()
			f.control.dec = entity.Decision{Reply: true}
			f.sender.err = tc.sendErr
			a := &recallObservingAgent{reply: tc.reply, err: tc.agentErr}
			if tc.count > 0 {
				a.diagnostics = diagnostics
			}
			f.svc.agent = agent.NewAgentService(a)
			core, logs := observer.New(zapcore.DebugLevel)
			baseLogger := zap.New(core).With(logger.S("trace_id", "group:g1"))
			ctx := logger.WithLogger(domain.WithSender(context.Background(), f.sender), baseLogger)
			if err := f.svc.HandleMessage(ctx, groupMsg(tc.name)); err != nil {
				t.Fatal(err)
			}
			entries := logs.FilterMessage("消息结局").All()
			if len(entries) != 1 || entries[0].Level != tc.level {
				t.Fatalf("每条消息应恰有一条指定级别结局：%v", entries)
			}
			fields := entries[0].ContextMap()
			if fields["outcome"] != tc.outcome || fields["recall_calls"] != tc.count || fields["trace_id"] != "group:g1" || fields["turn_id"] == "" || fields["turn_id"] == nil {
				t.Fatalf("结局字段不符：%v", fields)
			}
			want := int64(0)
			if tc.count != 0 {
				want = 1
			}
			for _, key := range []string{"recall_hit_calls", "recall_empty_calls", "recall_skipped_calls", "recall_failed_calls", "recall_fallback_calls"} {
				if fields[key] != want {
					t.Errorf("%s = %v，期望 %d", key, fields[key], want)
				}
			}
			entry := logs.FilterMessage("收到消息").All()
			if len(entry) != 1 || entry[0].ContextMap()["turn_id"] != fields["turn_id"] {
				t.Fatalf("入口与结局的 turn_id 必须一致：%v / %v", entry, fields)
			}
		})
	}
}

func TestNoRecallFieldsBeforeAgent(t *testing.T) {
	f := newTailFixture()
	f.control.dec = entity.Decision{Reply: false}
	core, logs := observer.New(zapcore.DebugLevel)
	ctx := logger.WithLogger(context.Background(), zap.New(core))
	if err := f.svc.HandleMessage(ctx, groupMsg("not-triggered")); err != nil {
		t.Fatal(err)
	}
	entries := logs.FilterMessage("消息结局").All()
	if len(entries) != 1 {
		t.Fatalf("应有唯一结局：%v", entries)
	}
	if _, exists := entries[0].ContextMap()["recall_calls"]; exists {
		t.Fatalf("未进入 Agent 不应伪装已收集召回终态：%v", entries[0].ContextMap())
	}
}
