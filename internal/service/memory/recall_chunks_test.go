package memory

import (
	"strings"
	"testing"
	"unicode/utf8"

	"plumebot/internal/domain/entity"
)

func chunkTestRow(id, stamp int64, user, body string) entity.RecallChunkMessage {
	return entity.RecallChunkMessage{ID: id, Version: 1, Message: entity.Message{
		UserID: user, Timestamp: stamp, Parts: []entity.ContentPart{{Type: entity.PartTypeText, Text: body}},
	}}
}

func TestRecallChunksJoinShortRepliesAcrossBucketsAndSkipNoise(t *testing.T) {
	source := entity.RecallSource{Kind: entity.RecallSourceMessageChunk, ID: 10, Version: 1, BucketStart: 600, SessionKey: "private:123"}
	question := chunkTestRow(1, 598, "12345678", "活动在哪里集合？")
	answer := chunkTestRow(2, 607, "87654321", "北门。")
	media := entity.RecallChunkMessage{ID: 3, Version: 1, Message: entity.Message{
		Timestamp: 608, Parts: []entity.ContentPart{{Type: entity.PartTypeImage}, {Type: entity.PartTypeText, Text: "🎉"}},
	}}
	later := chunkTestRow(4, 740, "999", "下一件事")
	docs := buildRecallMessageChunks(source, []entity.RecallChunkMessage{question, answer, media, later})
	if len(docs) != 2 || len(docs[0].MessageSpans) != 2 || len(docs[1].MessageSpans) != 1 ||
		*docs[0].EventFrom != 598 || *docs[0].EventTo != 607 || *docs[1].EventFrom != 740 {
		t.Fatalf("首块保留紧邻问答，媒体噪声和大间隔不应误合并: %#v", docs)
	}
	first := []rune(docs[0].Text)
	for i, want := range []string{"活动在哪里集合？", "北门。"} {
		span := docs[0].MessageSpans[i]
		if got := string(first[span.FromRune:span.ToRune]); got != want || span.MessageID != int64(i+1) {
			t.Fatalf("正文映射错误：%q != %q, %+v", got, want, span)
		}
	}
	if strings.Contains(docs[0].Text, "12345678") || strings.Contains(docs[0].Text, "87654321") {
		t.Fatalf("不应在 embedding 文本中附加用户号码: %q", docs[0].Text)
	}
	if onlyPrefix := buildRecallMessageChunks(source, []entity.RecallChunkMessage{question, media}); len(onlyPrefix) != 0 {
		t.Fatalf("前缀不能独自产生证据: %v", onlyPrefix)
	}
}

func TestRecallChunksBoundMessagesAndKeepOneOverlap(t *testing.T) {
	source := entity.RecallSource{Kind: entity.RecallSourceMessageChunk, ID: 1, Version: 1, SessionKey: "group"}
	var rows []entity.RecallChunkMessage
	for i := int64(1); i <= 10; i++ {
		rows = append(rows, chunkTestRow(i, i, "user", "短回复"))
	}
	docs := buildRecallMessageChunks(source, rows)
	if len(docs) != 2 || len(docs[0].MessageSpans) != 8 || len(docs[1].MessageSpans) != 3 ||
		docs[0].MessageSpans[7].MessageID != 8 || docs[1].MessageSpans[0].MessageID != 8 {
		t.Fatalf("分块没有保留正确的上限和单条重叠: %+v", docs)
	}
}

func TestRecallLongChunksPreferBoundaryAndKeepTail(t *testing.T) {
	source := entity.RecallSource{Kind: entity.RecallSourceMessageChunk, ID: 1, Version: 1, SessionKey: "group"}
	start := strings.Repeat("甲", 390) + "。"
	tail := strings.Repeat("乙", 710) + "收尾"
	docs := buildRecallMessageChunks(source, []entity.RecallChunkMessage{chunkTestRow(1, 50, "u", start+tail)})
	var body strings.Builder
	for _, doc := range docs {
		if utf8.RuneCountInString(doc.Text) > 600 || !utf8.ValidString(doc.Text) || len(doc.MessageSpans) != 1 {
			t.Fatalf("长消息切块不合法：%+v", doc)
		}
		span := doc.MessageSpans[0]
		body.WriteString(string([]rune(doc.Text)[span.FromRune:span.ToRune]))
	}
	if len(docs) != 3 || !strings.HasSuffix(docs[0].Text, "。") || body.String() != start+tail {
		t.Fatal("没有优先使用句子边界，或长消息尾部丢失")
	}
	source.Kind = entity.RecallSourceSummaryChunk
	source.Summary = &entity.Summary{Text: start + "\n\n" + tail, Decisions: []string{"保留决定"}, CreatedAt: 99999}
	docs = buildRecallSummaryChunks(source)
	if len(docs) < 2 || !strings.Contains(docs[len(docs)-1].Text, "保留决定") {
		t.Fatalf("摘要分段丢失决定: %+v", docs)
	}
	for _, doc := range docs {
		if doc.EventFrom != nil || doc.EventTo != nil || utf8.RuneCountInString(doc.Text) > 600 {
			t.Fatal("摘要使用了非事件时间，或超出块上限")
		}
	}
}

func TestRecallDedupPrefersMatchingOriginalButKeepsDistinctSpans(t *testing.T) {
	from, to := int64(100), int64(105)
	summary := entity.RecallCandidate{Document: entity.RecallDocument{
		Kind: entity.RecallSourceSummaryChunk, SessionKey: "group", EventFrom: &from, EventTo: &to, Text: "确定在园区北门集合",
	}}
	raw := entity.RecallCandidate{Document: entity.RecallDocument{Kind: entity.RecallSourceMessageChunk, SessionKey: "group"},
		Messages: []entity.RecallMessage{{ID: 1, Timestamp: 104, Text: "确定在园区北门集合"}}}
	longContinuation := raw
	longContinuation.Messages = []entity.RecallMessage{{ID: 1, Timestamp: 104, Text: "确定在园区北门集合"}, {ID: 1, Timestamp: 104, Text: "后半段另有重要内容"}}
	summaryOther := summary
	summaryOther.Document.SessionKey = "private:123"
	items := mergeRecallItems([]entity.RecallCandidate{summary, raw, longContinuation, summaryOther}, 3)
	if len(items) != 3 || items[0].Kind != entity.RecallSourceMessageChunk ||
		len(items[1].Messages) != 1 || items[1].Messages[0].Text != "后半段另有重要内容" || items[2].Kind != entity.RecallSourceSummaryChunk {
		t.Fatalf("原文优先、跨会话边界或重叠去重不正确: %+v", items)
	}
}
