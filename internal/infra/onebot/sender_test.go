package onebot

import (
	"path/filepath"
	"strconv"
	"testing"

	zero "github.com/wdvxdr1123/ZeroBot"

	"plumebot/internal/domain/entity"
)

// TestReplyToChainPlainText 纯文本回复 → 单 text 段。
func TestReplyToChainPlainText(t *testing.T) {
	ev := &zero.Event{MessageID: 123, UserID: 456}
	chain := replyToChain(entity.Reply{
		Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: "你好"}},
	}, ev)
	if len(chain) != 1 {
		t.Fatalf("纯文本应只有 1 段, 实际 %d: %+v", len(chain), chain)
	}
	if chain[0].Type != "text" || chain[0].Data["text"] != "你好" {
		t.Errorf("text 段错误: %+v", chain[0])
	}
}

// TestReplyToChainQuoteAndAt 引用 + @ 触发者 + 文本 → reply/at/text 三段。
func TestReplyToChainQuoteAndAt(t *testing.T) {
	ev := &zero.Event{MessageID: 123, UserID: 456}
	chain := replyToChain(entity.Reply{
		Quote:    true,
		At:       "sender",
		Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: "hi"}},
	}, ev)
	if len(chain) != 3 {
		t.Fatalf("引用+@+文本应为 3 段, 实际 %d: %+v", len(chain), chain)
	}
	if chain[0].Type != "reply" || chain[0].Data["id"] != "123" {
		t.Errorf("reply 段错误（应引用触发消息 id）: %+v", chain[0])
	}
	if chain[1].Type != "at" || chain[1].Data["qq"] != "456" {
		t.Errorf("at 段错误（应 @ 触发者）: %+v", chain[1])
	}
	if chain[2].Type != "text" {
		t.Errorf("text 段错误: %+v", chain[2])
	}
}

// TestReplyToChainAtSpecificID At 为具体 user_id → @ 该用户。
func TestReplyToChainAtSpecificID(t *testing.T) {
	ev := &zero.Event{MessageID: 123, UserID: 456}
	chain := replyToChain(entity.Reply{
		At:       "789",
		Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: "hi"}},
	}, ev)
	if len(chain) != 2 || chain[0].Type != "at" || chain[0].Data["qq"] != "789" {
		t.Errorf("at 指定 id 段错误: %+v", chain)
	}
}

// TestReplyToChainAtInvalidIDIgnored At 非法 → 忽略不 @，不报错。
func TestReplyToChainAtInvalidIDIgnored(t *testing.T) {
	ev := &zero.Event{MessageID: 123, UserID: 456}
	chain := replyToChain(entity.Reply{
		At:       "not-a-number",
		Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: "hi"}},
	}, ev)
	if len(chain) != 1 || chain[0].Type != "text" {
		t.Errorf("非法 at id 应忽略, 实际 %+v", chain)
	}
}

// TestReplyToChainAtSenderUserIDZero 防御：事件 UserID 为 0 时 At="sender" 应跳过不 @
// （message.At(0) 会退化为 AtAll 即 @全体，绝不允许误 @ 全群）。
func TestReplyToChainAtSenderUserIDZero(t *testing.T) {
	ev := &zero.Event{MessageID: 123, UserID: 0}
	chain := replyToChain(entity.Reply{
		At:       "sender",
		Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: "hi"}},
	}, ev)
	for _, seg := range chain {
		if seg.Type == "at" {
			t.Fatalf("UserID=0 时不应产生 at 段（防 AtAll）: %+v", chain)
		}
	}
}

// TestReplyToChainFaceAndImage face/image 段转换（image path → file:///）。
func TestReplyToChainFaceAndImage(t *testing.T) {
	ev := &zero.Event{MessageID: 123, UserID: 456}
	chain := replyToChain(entity.Reply{
		Segments: []entity.Segment{
			{Kind: entity.SegmentKindFace, Face: 14},
			{Kind: entity.SegmentKindImage, Image: &entity.ImageRef{Source: entity.ImageSourcePath, Value: `C:\img\x.png`}},
		},
	}, ev)
	if len(chain) != 2 {
		t.Fatalf("face+image 应为 2 段, 实际 %d: %+v", len(chain), chain)
	}
	if chain[0].Type != "face" || chain[0].Data["id"] != "14" {
		t.Errorf("face 段错误: %+v", chain[0])
	}
	want := "file:///" + filepath.ToSlash(`C:\img\x.png`)
	if chain[1].Type != "image" || chain[1].Data["file"] != want {
		t.Errorf("image path 段错误: %+v, want file=%q", chain[1], want)
	}
}

// TestReplyToChainImageURLAndBase64 image url/base64 来源转换。
func TestReplyToChainImageURLAndBase64(t *testing.T) {
	ev := &zero.Event{MessageID: 123, UserID: 456}
	chain := replyToChain(entity.Reply{
		Segments: []entity.Segment{
			{Kind: entity.SegmentKindImage, Image: &entity.ImageRef{Source: entity.ImageSourceURL, Value: "https://x/y.png"}},
			{Kind: entity.SegmentKindImage, Image: &entity.ImageRef{Source: entity.ImageSourceBase64, Value: "AAAA"}},
		},
	}, ev)
	if chain[0].Type != "image" || chain[0].Data["file"] != "https://x/y.png" {
		t.Errorf("image url 段错误: %+v", chain[0])
	}
	if chain[1].Type != "image" || chain[1].Data["file"] != "base64://AAAA" {
		t.Errorf("image base64 段错误: %+v", chain[1])
	}
}

// TestReplyToChainAtSegmentsGroup 群聊混排文本与多个 at 段，保持顺序并按 Target 去重。
func TestReplyToChainAtSegmentsGroup(t *testing.T) {
	ev := &zero.Event{MessageID: 123, GroupID: 999, UserID: 456, MessageType: "group"}
	chain := replyToChain(entity.Reply{
		Segments: []entity.Segment{
			{Kind: entity.SegmentKindText, Text: "组队："},
			{Kind: entity.SegmentKindAt, Target: "10001"},
			{Kind: entity.SegmentKindText, Text: " "},
			{Kind: entity.SegmentKindAt, Target: "10002"},
			{Kind: entity.SegmentKindAt, Target: "10001"}, // 重复应去重
		},
	}, ev)
	if len(chain) != 4 {
		t.Fatalf("去重后应为 4 段, 实际 %d: %+v", len(chain), chain)
	}
	if chain[0].Type != "text" || chain[0].Data["text"] != "组队：" {
		t.Errorf("第 0 段应为 text: %+v", chain[0])
	}
	if chain[1].Type != "at" || chain[1].Data["qq"] != "10001" {
		t.Errorf("第 1 段应为 at 10001: %+v", chain[1])
	}
	if chain[2].Type != "text" || chain[2].Data["text"] != " " {
		t.Errorf("第 2 段应为空格 text: %+v", chain[2])
	}
	if chain[3].Type != "at" || chain[3].Data["qq"] != "10002" {
		t.Errorf("第 3 段应为 at 10002: %+v", chain[3])
	}
}

// TestReplyToChainAtSegmentsPrivate 私聊时 at 段降级为 "@<Target>" 纯文本。
func TestReplyToChainAtSegmentsPrivate(t *testing.T) {
	ev := &zero.Event{MessageID: 123, GroupID: 0, UserID: 456, MessageType: "private"}
	chain := replyToChain(entity.Reply{
		Segments: []entity.Segment{
			{Kind: entity.SegmentKindText, Text: "通知 "},
			{Kind: entity.SegmentKindAt, Target: "10001"},
		},
	}, ev)
	if len(chain) != 2 {
		t.Fatalf("私聊降级应为 2 段, 实际 %d: %+v", len(chain), chain)
	}
	if chain[1].Type != "text" || chain[1].Data["text"] != "@10001" {
		t.Errorf("私聊 at 段应降级为 @10001 文本, 实际 %+v", chain[1])
	}
}

// TestReplyToChainAtSegmentsDedupWithReplyAt Reply.At 与 at 段指向同一用户时只 @ 一次。
func TestReplyToChainAtSegmentsDedupWithReplyAt(t *testing.T) {
	ev := &zero.Event{MessageID: 123, GroupID: 999, UserID: 10001, MessageType: "group"}
	chain := replyToChain(entity.Reply{
		At: "sender",
		Segments: []entity.Segment{
			{Kind: entity.SegmentKindAt, Target: "10001"},
			{Kind: entity.SegmentKindAt, Target: "10002"},
			{Kind: entity.SegmentKindText, Text: "hi"},
		},
	}, ev)
	var ats []string
	for _, seg := range chain {
		if seg.Type == "at" {
			ats = append(ats, seg.Data["qq"])
		}
	}
	if len(ats) != 2 || ats[0] != "10001" || ats[1] != "10002" {
		t.Fatalf("应只 @ 10001 和 10002 各一次, 实际 %v", ats)
	}
}

// TestReplyToChainAtSegmentsCapAndInvalid 超过 30 个 at 段截断，非法目标/all 忽略。
func TestReplyToChainAtSegmentsCapAndInvalid(t *testing.T) {
	ev := &zero.Event{GroupID: 999, UserID: 456, MessageType: "group"}
	segs := []entity.Segment{
		{Kind: entity.SegmentKindAt, Target: "all"},
		{Kind: entity.SegmentKindAt, Target: "0"},
		{Kind: entity.SegmentKindAt, Target: "abc"},
	}
	for i := 0; i < 35; i++ {
		segs = append(segs, entity.Segment{Kind: entity.SegmentKindAt, Target: strconv.Itoa(10000 + i)})
	}
	chain := replyToChain(entity.Reply{Quote: true, Segments: segs}, ev)
	atCount := 0
	for _, seg := range chain {
		if seg.Type == "reply" {
			t.Fatalf("MessageID 为 0 时不应生成 reply 段: %+v", seg)
		}
		if seg.Type == "at" {
			atCount++
			if seg.Data["qq"] == "all" || seg.Data["qq"] == "0" {
				t.Fatalf("不应生成非法 at: %+v", seg)
			}
		}
	}
	if atCount != maxAtSegments {
		t.Fatalf("at 段上限应截断为 %d，实际 %d", maxAtSegments, atCount)
	}
}

// TestReplyToChainMarkdownFallback OneBot 下 markdown 段按 FallbackText → Content 降级为纯文本，纯模板无降级文本时跳过并忽略 Keyboard。
func TestReplyToChainMarkdownFallback(t *testing.T) {
	ev := &zero.Event{GroupID: 999, UserID: 456, MessageType: "group"}
	chain := replyToChain(entity.Reply{
		Segments: []entity.Segment{
			{
				Kind: entity.SegmentKindMarkdown,
				Markdown: &entity.MarkdownPayload{
					Content:      "**加粗内容**",
					FallbackText: "降级文案",
					Keyboard:     &entity.KeyboardPayload{TemplateID: "kb_1"},
				},
			},
			{
				Kind: entity.SegmentKindMarkdown,
				Markdown: &entity.MarkdownPayload{
					Content: "# 标题正文",
				},
			},
			{
				Kind: entity.SegmentKindMarkdown,
				Markdown: &entity.MarkdownPayload{
					TemplateID: "tpl_only",
				},
			},
			{
				Kind: entity.SegmentKindMarkdown,
			},
		},
	}, ev)
	if len(chain) != 2 {
		t.Fatalf("应仅保留 2 条降级文本段，实际 %d: %+v", len(chain), chain)
	}
	if chain[0].Type != "text" || chain[0].Data["text"] != "降级文案" {
		t.Errorf("应优先使用 FallbackText，实际 %+v", chain[0])
	}
	if chain[1].Type != "text" || chain[1].Data["text"] != "# 标题正文" {
		t.Errorf("无 FallbackText 时应回退 Content，实际 %+v", chain[1])
	}
}
