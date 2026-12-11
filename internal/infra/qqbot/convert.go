package qqbot

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"plumebot/internal/domain/entity"
)

const (
	EventGroupAtMessageCreate = "GROUP_AT_MESSAGE_CREATE"
	EventGroupMessageCreate   = "GROUP_MESSAGE_CREATE"
	EventC2CMessageCreate     = "C2C_MESSAGE_CREATE"
)

var noticeEventTypes = map[string]struct{}{
	"GROUP_ADD_ROBOT":   {},
	"GROUP_DEL_ROBOT":   {},
	"FRIEND_ADD":        {},
	"FRIEND_DEL":        {},
	"C2C_MSG_REJECT":    {},
	"C2C_MSG_RECEIVE":   {},
	"GROUP_MSG_REJECT":  {},
	"GROUP_MSG_RECEIVE": {},
}

var mentionTagRe = regexp.MustCompile(`<@!?([A-Za-z0-9_-]+)>`)

type wsMessageData struct {
	ID          string          `json:"id"`
	Content     string          `json:"content"`
	Timestamp   json.RawMessage `json:"timestamp"`
	GroupOpenID string          `json:"group_openid"`
	GroupID     string          `json:"group_id"`
	Author      wsAuthor        `json:"author"`
	Attachments []wsAttachment  `json:"attachments"`
	Mentions    []wsMention     `json:"mentions"`
}

type wsAuthor struct {
	ID             string          `json:"id"`
	UserOpenID     string          `json:"user_openid"`
	MemberOpenID   string          `json:"member_openid"`
	UnionOpenID    string          `json:"union_openid"`
	Username       string          `json:"username"`
	MemberNickname string          `json:"member_nickname"`
	MemberRole     json.RawMessage `json:"member_role"`
	Bot            bool            `json:"bot"`
	IsYou          *bool           `json:"is_you"`
}

type wsMention struct {
	ID           string `json:"id"`
	UserOpenID   string `json:"user_openid"`
	MemberOpenID string `json:"member_openid"`
	UnionOpenID  string `json:"union_openid"`
	Username     string `json:"username"`
	Bot          bool   `json:"bot"`
	IsYou        *bool  `json:"is_you"`
	Scope        string `json:"scope"`
}

type wsAttachment struct {
	ContentType string `json:"content_type"`
	Filename    string `json:"filename"`
	URL         string `json:"url"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Size        int64  `json:"size"`
}

type wsNoticeData struct {
	GroupOpenID    string          `json:"group_openid"`
	GroupID        string          `json:"group_id"`
	OpMemberOpenID string          `json:"op_member_openid"`
	OpenID         string          `json:"openid"`
	UserOpenID     string          `json:"user_openid"`
	MemberOpenID   string          `json:"member_openid"`
	Timestamp      json.RawMessage `json:"timestamp"`
}

type convertedMessage struct {
	Message       entity.Message
	RawMsgID      string
	GroupOpenID   string
	AuthorOpenID  string
	AuthorRole    string
	MentionsCount int
}

// convertMessageEvent 将官方网关消息事件转为领域消息，自回声或非消息事件返回 ok=false。
func convertMessageEvent(ev DispatchEvent, idmap *IDMap, appID string) (convertedMessage, bool, error) {
	var msgType string
	var defaultMentioned bool
	var trimLeadingSpace bool

	switch ev.Type {
	case EventGroupAtMessageCreate:
		msgType = "group"
		defaultMentioned = true
		trimLeadingSpace = true
	case EventGroupMessageCreate:
		msgType = "group"
		defaultMentioned = false
	case EventC2CMessageCreate:
		msgType = "private"
		defaultMentioned = true
	default:
		return convertedMessage{}, false, nil
	}

	if idmap == nil {
		return convertedMessage{}, false, errors.New("qqbot convert: idmap 不能为空")
	}

	var d wsMessageData
	if err := json.Unmarshal(ev.Data, &d); err != nil {
		return convertedMessage{}, false, fmt.Errorf("qqbot convert: 解析 %s 载荷失败: %w", ev.Type, err)
	}

	authorOpenID, isSelfEcho := resolveAuthorOpenID(msgType, d.Author, appID, ev.BotUserID, ev.BotUsername)
	if isSelfEcho {
		return convertedMessage{}, false, nil
	}
	if authorOpenID == "" {
		return convertedMessage{}, false, fmt.Errorf("qqbot convert: %s 缺少发送者 openid", ev.Type)
	}

	var groupOpenID, groupShortID string
	if msgType == "group" {
		groupOpenID = firstNonEmpty(d.GroupOpenID, d.GroupID)
		if groupOpenID == "" {
			return convertedMessage{}, false, fmt.Errorf("qqbot convert: %s 缺少 group_openid", ev.Type)
		}
		var err error
		groupShortID, err = idmap.ResolveOrCreate(IDKindGroup, groupOpenID)
		if err != nil {
			return convertedMessage{}, false, fmt.Errorf("qqbot convert: 映射群 openid 失败: %w", err)
		}
	}

	userShortID, err := idmap.ResolveOrCreate(IDKindUser, authorOpenID)
	if err != nil {
		return convertedMessage{}, false, fmt.Errorf("qqbot convert: 映射用户 openid 失败: %w", err)
	}

	ts := parseQQBotTimestamp(d.Timestamp)
	rawMsgID := strings.TrimSpace(d.ID)
	messageID := rawMsgID
	if messageID == "" {
		messageID = synthesizeMessageID(ev.Type, groupOpenID, authorOpenID, ts, d.Content)
	}

	mentioned := defaultMentioned
	mentionLookup := make(map[string]wsMention, len(d.Mentions)*4)
	for _, m := range d.Mentions {
		for _, rawID := range []string{m.ID, m.UserOpenID, m.MemberOpenID, m.UnionOpenID} {
			if key := normalizeMentionKey(rawID); key != "" {
				mentionLookup[key] = m
			}
		}
		if isMentionBot(m, appID, ev.BotUserID, ev.BotUsername) {
			mentioned = true
		}
	}
	if ev.Type == EventGroupMessageCreate && mentioned && !mentionTagRe.MatchString(d.Content) {
		trimLeadingSpace = true
	}

	parts, contentMentionsBot, err := convertContentParts(
		d.Content,
		trimLeadingSpace,
		appID,
		ev.BotUserID,
		ev.BotUsername,
		mentionLookup,
		idmap,
	)
	if err != nil {
		return convertedMessage{}, false, err
	}
	if contentMentionsBot {
		mentioned = true
	}

	for _, att := range d.Attachments {
		if part, ok := convertAttachmentPart(att); ok {
			parts = append(parts, part)
		}
	}

	return convertedMessage{
		Message: entity.Message{
			MessageID:   messageID,
			GroupID:     groupShortID,
			UserID:      userShortID,
			SenderName:  firstNonEmpty(d.Author.MemberNickname, d.Author.Username),
			Parts:       parts,
			Timestamp:   ts,
			MessageType: msgType,
			Mentioned:   mentioned,
		},
		RawMsgID:      rawMsgID,
		GroupOpenID:   groupOpenID,
		AuthorOpenID:  authorOpenID,
		AuthorRole:    normalizeMemberRole(d.Author.MemberRole),
		MentionsCount: len(d.Mentions),
	}, true, nil
}

func convertNoticeEvent(ev DispatchEvent, idmap *IDMap) (entity.Event, bool, error) {
	if _, ok := noticeEventTypes[ev.Type]; !ok {
		return entity.Event{}, false, nil
	}
	if idmap == nil {
		return entity.Event{}, false, errors.New("qqbot convert: idmap 不能为空")
	}

	var d wsNoticeData
	if len(ev.Data) > 0 {
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			return entity.Event{}, false, fmt.Errorf("qqbot convert: 解析通知 %s 载荷失败: %w", ev.Type, err)
		}
	}

	var groupShortID, userShortID string
	if groupOpenID := firstNonEmpty(d.GroupOpenID, d.GroupID); groupOpenID != "" {
		var err error
		groupShortID, err = idmap.ResolveOrCreate(IDKindGroup, groupOpenID)
		if err != nil {
			return entity.Event{}, false, fmt.Errorf("qqbot convert: 映射通知群 openid 失败: %w", err)
		}
	}
	if userOpenID := firstNonEmpty(d.OpMemberOpenID, d.OpenID, d.UserOpenID, d.MemberOpenID); userOpenID != "" {
		var err error
		userShortID, err = idmap.ResolveOrCreate(IDKindUser, userOpenID)
		if err != nil {
			return entity.Event{}, false, fmt.Errorf("qqbot convert: 映射通知用户 openid 失败: %w", err)
		}
	}

	return entity.Event{
		Type:      entity.EventNotice,
		SubType:   ev.Type,
		GroupID:   groupShortID,
		UserID:    userShortID,
		Timestamp: parseQQBotTimestamp(d.Timestamp),
		RawJSON:   string(ev.Data),
	}, true, nil
}

func resolveAuthorOpenID(msgType string, author wsAuthor, appID, botUserID, botUsername string) (openID string, selfEcho bool) {
	switch msgType {
	case "group":
		openID = firstNonEmpty(author.MemberOpenID, author.ID, author.UserOpenID, author.UnionOpenID)
	case "private":
		openID = firstNonEmpty(author.UserOpenID, author.ID, author.MemberOpenID, author.UnionOpenID)
	default:
		openID = firstNonEmpty(author.ID, author.UserOpenID, author.MemberOpenID, author.UnionOpenID)
	}
	if author.IsYou != nil && *author.IsYou {
		return "", true
	}
	for _, cand := range []string{openID, author.ID, author.UserOpenID, author.MemberOpenID, author.UnionOpenID} {
		if isBotIdentity(cand, appID, botUserID) {
			return "", true
		}
	}
	if author.IsYou == nil && author.Bot &&
		strings.TrimSpace(botUsername) != "" &&
		strings.TrimSpace(author.Username) == strings.TrimSpace(botUsername) {
		return "", true
	}
	return openID, false
}

func normalizeMentionKey(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

func isMentionAll(m wsMention) bool {
	return strings.EqualFold(strings.TrimSpace(m.Scope), "all")
}

func isMentionBot(m wsMention, appID, botUserID, botUsername string) bool {
	if m.IsYou != nil && *m.IsYou {
		return true
	}
	if isBotIdentity(m.ID, appID, botUserID) ||
		isBotIdentity(m.UserOpenID, appID, botUserID) ||
		isBotIdentity(m.MemberOpenID, appID, botUserID) ||
		isBotIdentity(m.UnionOpenID, appID, botUserID) {
		return true
	}
	if m.IsYou != nil && !*m.IsYou {
		return false
	}
	if m.Bot &&
		strings.TrimSpace(botUsername) != "" &&
		strings.TrimSpace(m.Username) == strings.TrimSpace(botUsername) {
		return true
	}
	return false
}

func isBotIdentity(candidate, appID, botUserID string) bool {
	c := strings.TrimSpace(candidate)
	if c == "" {
		return false
	}
	if a := strings.TrimSpace(appID); a != "" && c == a {
		return true
	}
	if b := strings.TrimSpace(botUserID); b != "" && c == b {
		return true
	}
	return false
}

func convertContentParts(
	content string,
	trimLeadingSpace bool,
	appID, botUserID, botUsername string,
	mentionLookup map[string]wsMention,
	idmap *IDMap,
) ([]entity.ContentPart, bool, error) {
	if content == "" {
		return nil, false, nil
	}

	var parts []entity.ContentPart
	mentionedBot := false
	strippedLeadingBotAt := false
	stripNextLeadingSpace := trimLeadingSpace
	lastIdx := 0

	matches := mentionTagRe.FindAllStringSubmatchIndex(content, -1)
	for _, loc := range matches {
		segText := content[lastIdx:loc[0]]
		if segText != "" {
			if stripNextLeadingSpace {
				segText = strings.TrimLeft(segText, " \t")
			}
			if segText != "" {
				parts = append(parts, entity.ContentPart{Type: entity.PartTypeText, Text: segText})
				stripNextLeadingSpace = false
			}
		}

		target := content[loc[2]:loc[3]]
		m, hasMention := mentionLookup[normalizeMentionKey(target)]
		switch {
		case isBotIdentity(target, appID, botUserID) || (hasMention && isMentionBot(m, appID, botUserID, botUsername)):
			mentionedBot = true
			// 移除句首 @bot 及其后的水平空白。
			if len(parts) == 0 && !strippedLeadingBotAt {
				stripNextLeadingSpace = true
				strippedLeadingBotAt = true
			}
		case strings.EqualFold(target, "everyone") || strings.EqualFold(target, "all") || (hasMention && isMentionAll(m)):
			parts = append(parts, entity.ContentPart{Type: entity.PartTypeAt, Text: "[@全体]"})
			stripNextLeadingSpace = false
		default:
			targetOpenID := target
			if hasMention {
				if resolved := firstNonEmpty(m.MemberOpenID, m.UserOpenID, m.ID, m.UnionOpenID); resolved != "" {
					targetOpenID = resolved
				}
			}
			shortUID, err := idmap.ResolveOrCreate(IDKindUser, targetOpenID)
			if err != nil {
				return nil, false, fmt.Errorf("qqbot convert: 映射 @成员 openid 失败: %w", err)
			}
			parts = append(parts, entity.ContentPart{Type: entity.PartTypeAt, Text: "[@" + shortUID + "]"})
			stripNextLeadingSpace = false
		}
		lastIdx = loc[1]
	}

	if tail := content[lastIdx:]; tail != "" {
		if stripNextLeadingSpace {
			tail = strings.TrimLeft(tail, " \t")
		}
		if tail != "" {
			parts = append(parts, entity.ContentPart{Type: entity.PartTypeText, Text: tail})
		}
	}

	return parts, mentionedBot, nil
}

func convertAttachmentPart(att wsAttachment) (entity.ContentPart, bool) {
	ct := normalizeMIMEType(att.ContentType)
	mediaURL := normalizeAttachmentURL(att.URL)
	if ct == "" && mediaURL == "" {
		return entity.ContentPart{}, false
	}

	switch {
	case strings.HasPrefix(ct, "image/"):
		return entity.ContentPart{
			Type:     entity.PartTypeImage,
			URL:      mediaURL,
			MIMEType: ct,
		}, true
	case strings.HasPrefix(ct, "audio/") || ct == "voice":
		return entity.ContentPart{
			Type:     entity.PartTypeAudio,
			URL:      mediaURL,
			MIMEType: ct,
		}, true
	case strings.HasPrefix(ct, "video/"):
		return entity.ContentPart{
			Type:     entity.PartTypeVideo,
			URL:      mediaURL,
			MIMEType: ct,
		}, true
	default:
		return entity.ContentPart{
			Type:     entity.PartTypeFile,
			URL:      mediaURL,
			MIMEType: ct,
		}, true
	}
}

func normalizeMIMEType(raw string) string {
	ct := strings.ToLower(strings.TrimSpace(raw))
	if idx := strings.IndexByte(ct, ';'); idx >= 0 {
		ct = strings.TrimSpace(ct[:idx])
	}
	return ct
}

func normalizeAttachmentURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return ""
	}
	switch {
	case strings.HasPrefix(u, "//"):
		if strings.HasPrefix(u, "///") {
			return ""
		}
		u = "https:" + u
	case len(u) >= 7 && strings.EqualFold(u[:7], "http://"):
		u = "http://" + u[7:]
	case len(u) >= 8 && strings.EqualFold(u[:8], "https://"):
		u = "https://" + u[8:]
	case strings.HasPrefix(u, "/") || strings.HasPrefix(u, `\`):
		return ""
	case strings.Contains(u, "://"):
		return ""
	default:
		hostPort := u
		if slashIdx := strings.IndexByte(hostPort, '/'); slashIdx >= 0 {
			hostPort = hostPort[:slashIdx]
		}
		if colonIdx := strings.IndexByte(hostPort, ':'); colonIdx >= 0 {
			portStr := hostPort[colonIdx+1:]
			port, err := strconv.Atoi(portStr)
			if err != nil || port < 1 || port > 65535 {
				return ""
			}
		}
		u = "https://" + u
	}
	parsed, err := url.Parse(u)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ""
	}
	return u
}

func parseQQBotTimestamp(raw json.RawMessage) int64 {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return time.Now().Unix()
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var str string
		if err := json.Unmarshal(raw, &str); err != nil {
			return time.Now().Unix()
		}
		str = strings.TrimSpace(str)
		if str == "" {
			return time.Now().Unix()
		}
		if t, err := time.Parse(time.RFC3339Nano, str); err == nil {
			return t.Unix()
		}
		if t, err := time.Parse(time.RFC3339, str); err == nil {
			return t.Unix()
		}
		if n, err := strconv.ParseInt(str, 10, 64); err == nil && n > 0 {
			if n > 1e12 {
				return n / 1000
			}
			return n
		}
		return time.Now().Unix()
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		if n > 1e12 {
			return n / 1000
		}
		return n
	}
	return time.Now().Unix()
}

func normalizeMemberRole(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" || s[0] != '"' {
		return ""
	}
	var role string
	if err := json.Unmarshal(raw, &role); err != nil {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "owner":
		return "owner"
	case "admin":
		return "admin"
	case "member":
		return "member"
	default:
		return ""
	}
}

func synthesizeMessageID(eventType, groupOpenID, authorOpenID string, ts int64, content string) string {
	sum := md5.Sum([]byte(eventType + "|" + groupOpenID + "|" + authorOpenID + "|" + strconv.FormatInt(ts, 10) + "|" + content))
	return "qqbot:" + strconv.FormatInt(ts, 10) + ":" + hex.EncodeToString(sum[:8])
}

func firstNonEmpty(candidates ...string) string {
	for _, c := range candidates {
		if trimmed := strings.TrimSpace(c); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
