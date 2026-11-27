package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"plumebot/internal/domain/entity"
)

const (
	recallChunkRunes    = 600
	recallChunkMessages = 8
	recallSpeakerRunes  = 6 // 最多「发言者8：」和换行
)

type recallChunkLine struct {
	row  entity.RecallChunkMessage
	text string
	size int
}

func buildRecallMessageChunks(source entity.RecallSource, rows []entity.RecallChunkMessage) []entity.RecallDocument {
	var docs []entity.RecallDocument
	var lines []recallChunkLine
	var previous *recallChunkLine
	used, newLines := 0, 0
	flush := func() {
		if newLines > 0 {
			docs = append(docs, makeRecallMessageChunk(source, len(docs), lines))
		}
		lines, used, newLines = nil, 0, 0
	}
	for _, row := range rows {
		text := recallMessageBody(row.Message)
		if text == "" {
			continue
		}
		stamp := row.Message.Timestamp
		pieces := splitRecallText(text, recallChunkRunes-recallSpeakerRunes)
		if source.UnknownMessageID == 0 && stamp < source.BucketStart {
			// 仅使用最近的一条可放进首块的前缀；不为前缀单独生成文档。
			previous = nil
			if len(pieces) == 1 {
				previous = &recallChunkLine{row: row, text: pieces[0], size: utf8.RuneCountInString(pieces[0]) + recallSpeakerRunes}
			}
			continue
		}
		if len(pieces) != 1 || stamp <= 0 {
			flush()
			previous = nil
			for _, piece := range pieces {
				docs = append(docs, makeRecallMessageChunk(source, len(docs), []recallChunkLine{{row: row, text: piece}}))
			}
			continue
		}
		line := recallChunkLine{row: row, text: pieces[0], size: utf8.RuneCountInString(pieces[0]) + recallSpeakerRunes}
		if len(lines) > 0 && stamp-lines[len(lines)-1].row.Message.Timestamp > entity.RecallChunkGapSeconds {
			flush()
			previous = nil
		}
		if len(lines) >= recallChunkMessages || used+line.size > recallChunkRunes {
			last := lines[len(lines)-1]
			flush()
			previous = &last
		}
		if len(lines) == 0 && previous != nil {
			gap := stamp - previous.row.Message.Timestamp
			if gap >= 0 && gap <= entity.RecallChunkGapSeconds && previous.size+line.size <= recallChunkRunes {
				lines = append(lines, *previous)
				used = previous.size
			}
		}
		previous = nil
		lines = append(lines, line)
		used += line.size
		newLines++
	}
	flush()
	return docs
}

func recallMessageBody(m entity.Message) string {
	var b strings.Builder
	for _, part := range m.Parts {
		switch part.Type {
		case entity.PartTypeText:
			if strings.TrimSpace(part.Text) != "未知内容" {
				b.WriteString(part.Text)
			}
		case entity.PartTypeImage:
			if desc := strings.TrimSpace(part.Description); desc != "" {
				b.WriteString("（图片描述：")
				b.WriteString(desc)
				b.WriteString("）")
			}
		}
	}
	text := strings.TrimSpace(b.String())
	if strings.IndexFunc(text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) < 0 {
		return ""
	}
	return text
}

func makeRecallMessageChunk(source entity.RecallSource, segment int, lines []recallChunkLine) entity.RecallDocument {
	var text strings.Builder
	spans := make([]entity.RecallMessageSpan, 0, len(lines))
	speakers := make(map[string]int, len(lines))
	offset := 0
	for n, line := range lines {
		if n != 0 {
			text.WriteByte('\n')
			offset++
		}
		user := line.row.Message.UserID
		speaker := speakers[user]
		if speaker == 0 {
			speaker = len(speakers) + 1
			speakers[user] = speaker
		}
		label := "发言者" + strconv.Itoa(speaker) + "："
		text.WriteString(label)
		offset += utf8.RuneCountInString(label)
		start := offset
		text.WriteString(line.text)
		offset += utf8.RuneCountInString(line.text)
		spans = append(spans, entity.RecallMessageSpan{MessageID: line.row.ID, Version: line.row.Version, FromRune: start, ToRune: offset})
	}
	var from, to *int64
	if first, last := lines[0].row.Message.Timestamp, lines[len(lines)-1].row.Message.Timestamp; first > 0 && last >= first {
		from, to = &first, &last
	}
	doc := recallChunkDocument(source, segment, text.String(), from, to)
	doc.MessageSpans = spans
	return doc
}

func buildRecallSummaryChunks(source entity.RecallSource) []entity.RecallDocument {
	if source.Summary == nil {
		return nil
	}
	summary := source.Summary
	parts := []string{strings.TrimSpace(summary.Text)}
	for _, decision := range summary.Decisions {
		if decision = strings.TrimSpace(decision); decision != "" {
			parts = append(parts, "决定："+decision)
		}
	}
	if keywords := strings.TrimSpace(strings.Join(summary.Keywords, "、")); keywords != "" {
		parts = append(parts, "关键词："+keywords)
	}
	var docs []entity.RecallDocument
	for _, piece := range splitRecallText(strings.Join(parts, "\n"), recallChunkRunes) {
		docs = append(docs, recallChunkDocument(source, len(docs), piece, summary.EventFrom, summary.EventTo))
	}
	return docs
}

func recallChunkDocument(source entity.RecallSource, segment int, text string, from, to *int64) entity.RecallDocument {
	hash := sha256.Sum256([]byte(text))
	return entity.RecallDocument{
		Kind: source.Kind, SourceID: source.ID, SegmentNo: segment, SessionKey: source.SessionKey,
		Version: source.Version, Text: text, ContentHash: hex.EncodeToString(hash[:]), EventFrom: from, EventTo: to,
	}
}

// splitRecallText 优先在接近长度上限的段落、换行或句尾切；无自然边界才按 rune 硬切。
func splitRecallText(text string, limit int) []string {
	var out []string
	runes := []rune(text)
	for len(runes) > 0 {
		end := min(limit, len(runes))
		if end < len(runes) {
			lower := end / 2
			if cut := recallTextBoundary(runes[:end], lower); cut > 0 {
				end = cut
			}
		}
		if piece := strings.TrimSpace(string(runes[:end])); piece != "" {
			out = append(out, piece)
		}
		runes = runes[end:]
	}
	return out
}

func recallTextBoundary(runes []rune, lower int) int {
	for i := len(runes) - 1; i > lower; i-- {
		if runes[i] == '\n' && runes[i-1] == '\n' {
			return i + 1
		}
	}
	for i := len(runes) - 1; i >= lower; i-- {
		if strings.ContainsRune("\n。！？!?；;", runes[i]) {
			return i + 1
		}
	}
	return 0
}
