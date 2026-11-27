package event

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

func TestChainOutboundOnionOrder(t *testing.T) {
	var trace []string
	mk := func(name string) OutboundMiddleware {
		return func(next OutboundHandler) OutboundHandler {
			return func(ctx context.Context, draft *ReplyDraft) error {
				trace = append(trace, name+":before")
				err := next(ctx, draft)
				trace = append(trace, name+":after")
				return err
			}
		}
	}
	h := chainOutbound([]OutboundMiddleware{mk("m1"), mk("m2")}, func(_ context.Context, _ *ReplyDraft) error {
		trace = append(trace, "final")
		return nil
	})
	if err := h(context.Background(), &ReplyDraft{}); err != nil {
		t.Fatalf("出站链执行失败: %v", err)
	}
	want := []string{"m1:before", "m2:before", "final", "m2:after", "m1:after"}
	if !reflect.DeepEqual(trace, want) {
		t.Fatalf("洋葱执行顺序 = %v, 期望 %v", trace, want)
	}

	// 中途短路：返回错误时不再进入 final。
	trace = nil
	abortErr := errors.New("abort")
	abort := func(_ OutboundHandler) OutboundHandler {
		return func(_ context.Context, _ *ReplyDraft) error {
			trace = append(trace, "abort")
			return abortErr
		}
	}
	h2 := chainOutbound([]OutboundMiddleware{mk("m1"), abort}, func(_ context.Context, _ *ReplyDraft) error {
		trace = append(trace, "final")
		return nil
	})
	if err := h2(context.Background(), &ReplyDraft{}); !errors.Is(err, abortErr) {
		t.Fatalf("短路应透传错误, 实际 %v", err)
	}
	wantAbort := []string{"m1:before", "abort", "m1:after"}
	if !reflect.DeepEqual(trace, wantAbort) {
		t.Fatalf("短路执行顺序 = %v, 期望 %v", trace, wantAbort)
	}
}

func TestStripSpeakerPrefix(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain", in: "你好啊", want: "你好啊"},
		{name: "leading_indent_preserved", in: "  \t缩进正文\n第二行", want: "  \t缩进正文\n第二行"},
		{name: "simple_qq", in: "[10001]: 你好", want: "你好"},
		{name: "simple_name", in: "[mifi]: 你好", want: "你好"},
		{name: "simple_no_space", in: "[10001]:你好", want: "你好"},
		{name: "composite", in: "[10001(小明)]: 你好", want: "你好"},
		{name: "composite_multi_spaces", in: "[bot1(mifi)]:   \t你好", want: "你好"},
		{name: "card_with_brackets", in: "[10001([摸鱼]小明)]: 你好", want: "你好"},
		{name: "card_with_unclosed_paren", in: "[10001(小明(备考中)]: 你好", want: "你好"},
		{name: "card_with_right_bracket", in: "[10001(小明]大王)]: 你好", want: "你好"},
		{name: "card_with_kaomoji_parens", in: "[10001((^_^))]: 你好", want: "你好"},
		{name: "card_with_close_bracket_kaomoji", in: "[10001(颜文字:)]小明)]: 你好", want: "你好"},
		{name: "multiple_prefixes", in: "[bot1(mifi)]: [10001(小明)]: 你好", want: "你好"},
		{name: "prefix_only_becomes_empty", in: "[10001(小明)]:   ", want: ""},
		{name: "guard_plan_list", in: "[方案一]: 先备份\n[方案二]: 再重启", want: "[方案一]: 先备份\n[方案二]: 再重启"},
		{name: "guard_short_numeric_ref", in: "[1]: https://example.com", want: "[1]: https://example.com"},
		{name: "guard_reference_paren", in: "[参考(1)]: 详见说明", want: "[参考(1)]: 详见说明"},
		{name: "guard_book_list", in: "[推荐书单] 这本书不错，见 [1]: https://example.com", want: "[推荐书单] 这本书不错，见 [1]: https://example.com"},
		{name: "guard_composite_false_positive", in: "[推荐(第1期)]: 内容", want: "[推荐(第1期)]: 内容"},
		{name: "guard_multiline_bracket", in: "[注意事项]\n[1]: 第一条", want: "[注意事项]\n[1]: 第一条"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripSpeakerPrefix(tc.in, "bot1", "mifi"); got != tc.want {
				t.Errorf("stripSpeakerPrefix(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestRespondPreservesNormalBracketListAndStripsKnownSpeaker(t *testing.T) {
	t.Run("正常方括号列表正文不被误剥除", func(t *testing.T) {
		f := newTailFixture()
		f.control.dec = entity.Decision{Reply: true}
		want := "[方案一]: 先备份\n[方案二]: 再重启"
		f.agent.reply = want
		if err := f.svc.HandleMessage(withSender(f.sender), groupMsg("m-list")); err != nil {
			t.Fatalf("HandleMessage 不应报错: %v", err)
		}
		if f.sender.calls != 1 || f.sender.last.Segments[0].Text != want {
			t.Fatalf("正文列表不应被误剥除: calls=%d got=%q want=%q", f.sender.calls, f.sender.last.Segments[0].Text, want)
		}
	})

	t.Run("已知bot名称与触发者前缀正确剥除", func(t *testing.T) {
		for _, reply := range []string{"[mifi]: 你好", "[10001(小明)]: 你好"} {
			f := newTailFixture()
			f.control.dec = entity.Decision{Reply: true}
			f.agent.reply = reply
			if err := f.svc.HandleMessage(withSender(f.sender), groupMsg("m-known")); err != nil {
				t.Fatalf("HandleMessage 不应报错: %v", err)
			}
			if f.sender.calls != 1 || f.sender.last.Segments[0].Text != "你好" {
				t.Fatalf("%q 剥除结果不符: calls=%d got=%q", reply, f.sender.calls, f.sender.last.Segments[0].Text)
			}
		}
	})
}

func TestRespondPrefixOnlyReplyFilteredAsEmpty(t *testing.T) {
	f := newTailFixture()
	f.control.dec = entity.Decision{Reply: true}
	f.agent.reply = "[10001(小明)]:   "

	core, logs := observer.New(zapcore.DebugLevel)
	ctx := logger.WithLogger(withSender(f.sender), zap.New(core))
	if err := f.svc.HandleMessage(ctx, groupMsg("m-empty")); err != nil {
		t.Fatalf("HandleMessage 不应报错: %v", err)
	}
	if f.sender.calls != 0 {
		t.Errorf("仅含前缀的回复不应发送, 实际发送 %d 次", f.sender.calls)
	}
	if f.control.onRepliedCalls != 0 {
		t.Errorf("仅含前缀的回复不应记账, 实际 %d 次", f.control.onRepliedCalls)
	}
	if len(f.store.saved) != 1 {
		t.Errorf("仅含前缀的回复不应落库 bot 消息, saved=%d", len(f.store.saved))
	}
	entries := logs.FilterMessage("消息结局").All()
	if len(entries) != 1 || entries[0].ContextMap()["outcome"] != string(OutcomeEmptyReply) {
		t.Fatalf("应记录唯一 OutcomeEmptyReply 结局, 实际 %+v", entries)
	}
}
