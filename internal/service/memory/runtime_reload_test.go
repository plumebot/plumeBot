package memory

import (
	"context"
	"strings"
	"sync"
	"testing"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/config"
)

type stubDescriber struct {
	text string
}

func (d *stubDescriber) Describe(_ context.Context, _ entity.ContentPart) (string, error) {
	return d.text, nil
}

func TestUpdateAgentRuntimeSwitchesPersonaPromptAndDescriber(t *testing.T) {
	ctx := context.Background()
	store := &builderStorage{
		persona: map[string]string{
			"Alpha": "我是 Alpha 人设",
			"Beta":  "我是 Beta 人设",
		},
		facts: map[string][]string{
			"g1|u1": {"事实1", "事实2", "事实3"},
		},
		jargon: map[string][]string{
			"g1": {"黑话1", "黑话2"},
		},
	}
	mem := NewMemoryService(
		NewWindow(),
		store,
		nil,
		BuilderConfig{
			AgentName: "Alpha",
			Prompt:    config.PromptConfig{FactsPerMember: 1, JargonCap: 1},
		},
		&stubDescriber{text: "旧描述"},
	)

	msg1 := bMsg("g1", "u1", "m1", txt("看看"), imgPart("https://example.com/1.png"))
	if _, err := mem.PersistMessage(ctx, msg1); err != nil {
		t.Fatalf("PersistMessage 1 失败: %v", err)
	}
	msgs1, err := mem.BuildMessages(ctx, msg1, "bot")
	if err != nil {
		t.Fatalf("BuildMessages 1 失败: %v", err)
	}
	sys1 := msgs1[0].Parts[0].Text
	if !strings.Contains(sys1, "我是 Alpha 人设") || !strings.Contains(sys1, "事实1") || strings.Contains(sys1, "事实2") || strings.Contains(sys1, "黑话2") {
		t.Fatalf("初始组装结果不符: %s", sys1)
	}
	if !strings.Contains(msgs1[len(msgs1)-1].Parts[0].Text, "旧描述") {
		t.Fatalf("初始应使用旧 describer, 实际: %s", msgs1[len(msgs1)-1].Parts[0].Text)
	}

	// 热更新为 Beta，放宽预算并关闭图片描述（describer=nil）。
	mem.UpdateAgentRuntime("Beta", config.PromptConfig{FactsPerMember: 3, JargonCap: 2}, nil)

	msg2 := bMsg("g1", "u1", "m2", txt("再看"), imgPart("https://example.com/2.png"))
	if _, err := mem.PersistMessage(ctx, msg2); err != nil {
		t.Fatalf("PersistMessage 2 失败: %v", err)
	}
	msgs2, err := mem.BuildMessages(ctx, msg2, "bot")
	if err != nil {
		t.Fatalf("BuildMessages 2 失败: %v", err)
	}
	sys2 := msgs2[0].Parts[0].Text
	if !strings.Contains(sys2, "我是 Beta 人设") || !strings.Contains(sys2, "事实3") || !strings.Contains(sys2, "黑话2") {
		t.Fatalf("热更新后组装结果不符: %s", sys2)
	}
	if !strings.Contains(msgs2[len(msgs2)-1].Parts[0].Text, "[图片]") {
		t.Fatalf("describer 置 nil 后应回退 [图片], 实际: %s", msgs2[len(msgs2)-1].Parts[0].Text)
	}
}

func TestUpdateAgentRuntimeConcurrentRace(t *testing.T) {
	ctx := context.Background()
	store := &builderStorage{
		persona: map[string]string{
			"Alpha": "Alpha 人设",
			"Beta":  "Beta 人设",
		},
	}
	mem := NewMemoryService(
		NewWindow(),
		store,
		nil,
		BuilderConfig{AgentName: "Alpha"},
		&stubDescriber{text: "图A"},
	)

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				if id%2 == 0 {
					mem.UpdateAgentRuntime("Alpha", config.PromptConfig{FactsPerMember: 2, JargonCap: 5}, &stubDescriber{text: "图A"})
				} else {
					mem.UpdateAgentRuntime("Beta", config.PromptConfig{FactsPerMember: 4, JargonCap: 10}, nil)
				}
			}
		}(i)
	}
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				msg := bMsg("g1", "u1", "", txt("hello"), imgPart("https://example.com/x.png"))
				if _, err := mem.BuildMessages(ctx, msg, "bot"); err != nil {
					t.Errorf("并发 BuildMessages 失败: %v", err)
				}
			}
		}()
	}
	wg.Wait()
}
