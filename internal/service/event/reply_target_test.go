package event

import (
	"context"
	"testing"

	"plumebot/internal/domain/entity"
)

// 本文件审计「回复对象」问题的发送侧机制（issue②：A 说“你是人机”、B 说 hello，
// bot 却对 B 回“你才是人机”）。
//
//	完整机制链：prompt ⑤ 无显式目标标记（见 service/memory 审计）→ 模型可能锚 A 的消息
//	→ 发送侧曾是纯文本无 @/引用 → 回复对象不明确。已修复：auto 群聊回复统一 @ 触发者
//	（TestAgentReplyAutoTargetsSender），发送侧 pin 到 B；prompt 侧标记仍未做（待评审）。
//	另一旁证：模型若确实带着“[QQ]: 开头”回复，respond 会剥掉前缀（TestRespondStripsLeadingQQPrefix），
//	仍会丢失对象指向 —— 该剥除仅处理“模型把 QQ 号当名字”的产出，昵称注入后应减少。

// TestAgentReplyAutoTargetsSender auto 主动发言（群聊非 @ 非私聊）：@ 触发者、不引用、文本内容不带前缀。
// 发送侧把回复 pin 到触发者：即使模型内容仍锚 A 的消息，“你才是人机”也会 @ B，对象从“群内所有人
// 各自认领”变成明确指向。
func TestAgentReplyAutoTargetsSender(t *testing.T) {
	r := agentReply(groupMsg("m1"), "你才是人机")
	if r.Quote {
		t.Errorf("auto 主动发言不应引用触发消息: %+v", r)
	}
	if r.At != "sender" {
		t.Errorf("auto 群聊回复应 @ 触发者（At=sender）, 实际 %q", r.At)
	}
	if len(r.Segments) != 1 || r.Segments[0].Kind != entity.SegmentKindText || r.Segments[0].Text != "你才是人机" {
		t.Errorf("应为纯文本段: %+v", r.Segments)
	}
}

// TestAgentReplyPrivateNoAt 私聊对方唯一：不 @、纯文本。
func TestAgentReplyPrivateNoAt(t *testing.T) {
	r := agentReply(entity.Message{MessageID: "p1", UserID: "u1", MessageType: "private"}, "好的")
	if r.At != "" || r.Quote {
		t.Errorf("私聊不应 @/引用: %+v", r)
	}
}

// TestRespondBotReplyCarriesDisplayName bot 自身回复以展示名（botName）入窗：
// 窗口内的 bot 回复 Message 带 SenderName=botName，后续组装渲染为 [botID(名称)]: 内容 而非纯 [QQ号]: 内容
// （speakerText 复合标识，渲染断言见 memory 包 speakerText 基线测试）。
func TestRespondBotReplyCarriesDisplayName(t *testing.T) {
	f := newTailFixture()
	f.control.dec = entity.Decision{Reply: true}
	if err := f.svc.tail(withSender(f.sender), groupMsg("m1")); err != nil {
		t.Fatalf("tail 不应报错: %v", err)
	}
	win, err := f.svc.memory.GetWindow(context.Background(), "g1")
	if err != nil {
		t.Fatalf("GetWindow 失败: %v", err)
	}
	if len(win) != 2 {
		t.Fatalf("窗口应含 [入站消息, bot 回复] 2 条, 实际 %d", len(win))
	}
	bot := win[1]
	if bot.UserID != "bot1" || bot.SenderName != "mifi" {
		t.Errorf("窗口内 bot 回复应 UserID=bot1/SenderName=mifi: %+v", bot)
	}
	if bot.SenderName == "" {
		t.Error("修复目标：bot 自身消息应带展示名，而非回落 QQ 号")
	}
}

// TestRespondStripsLeadingQQPrefix 剥前缀循环：模型若以 "[10001]: …" 开头回复，
// 出站中间件会剥掉前缀及紧跟的水平空白再发送和持久化，不再残留前导空格。
func TestRespondStripsLeadingQQPrefix(t *testing.T) {
	f := newTailFixture()
	f.control.dec = entity.Decision{Reply: true}
	f.agent.reply = "[10001]: 你才是人机"

	if err := f.svc.tail(withSender(f.sender), groupMsg("m1")); err != nil {
		t.Fatalf("tail 不应报错: %v", err)
	}
	if f.sender.calls != 1 {
		t.Fatalf("应发送 1 次, 实际 %d", f.sender.calls)
	}
	got := f.sender.last.Segments[0].Text
	if got != "你才是人机" {
		t.Errorf("剥前缀后发送文本 = %q，期望 \"你才是人机\"", got)
	}
	if len(f.store.saved) != 2 || f.store.saved[1].Parts[0].Text != "你才是人机" {
		t.Errorf("持久化 bot 回复应为剥除前缀后的干净文本, 实际 %+v", f.store.saved)
	}
}
