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
	// EventGroupAtMessageCreate 是 QQ 官方群聊 @机器人消息事件类型。
	EventGroupAtMessageCreate = "GROUP_AT_MESSAGE_CREATE"
	// EventGroupMessageCreate 是 QQ 官方群聊全量消息事件类型（需群聊全量消息权限）。
	EventGroupMessageCreate = "GROUP_MESSAGE_CREATE"
	// EventC2CMessageCreate 是 QQ 官方单聊 C2C 消息事件类型。
	EventC2CMessageCreate = "C2C_MESSAGE_CREATE"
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

// mentionTagRe 匹配 QQ 官方协议中的 <@openid> / <@!openid> 提及标签。
var mentionTagRe = regexp.MustCompile(`<@!?([A-Za-z0-9_-]+)>`)

type wsMessageData struct {
	ID          string         `json:"id"`
	Content     string         `json:"content"`
	Timestamp   json.RawMessage `json:"timestamp"`
	GroupOpenID string         `json:"group_openid"`
	GroupID     string         `json:"group_id"`
	Author      wsAuthor       `json:"author"`
	Attachments []wsAttachment `json:"attachments"`
	Mentions    []wsMention    `json:"mentions"`
}

type wsAuthor struct {
	ID             string          `json:"id"`
	UserOpenID     string          `json:"user_openid"`
	MemberOpenID   string          `json:"member_openid"`
	Username       string          `json:"username"`
	MemberNickname string          `json:"member_nickname"`
	MemberRole     json.RawMessage `json:"member_role"`
}

type wsMention struct {
	ID           string `json:"id"`
	UserOpenID   string `json:"user_openid"`
	MemberOpenID string `json:"member_openid"`
	Username     string `json:"username"`
	Bot          bool   `json:"bot"`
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

// convertedMessage 承载入站 QQ 官方消息转换后的领域消息与发送瞬间所需的原始路由标识。
type convertedMessage struct {
	Message      entity.Message
	RawMsgID     string // 官方原始 d.id（非空时用于被动回复携带 msg_id；合成 ID 不回传给官方 API）
	GroupOpenID  string // 群聊原始 group_openid（私聊为空）
	AuthorOpenID string // 发言者原始 member_openid / user_openid
	AuthorRole   string // 归一化成员角色："owner" | "admin" | "member" | ""
}

// convertMessageEvent 将网关下发的消息类事件转换为领域层 entity.Message 与原始开放平台标识。
// 返回 ok=false 表示非消息类事件；若识别为机器人自回声则返回 ok=false 且 err=nil 跳过。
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

	authorOpenID, isSelfEcho := resolveAuthorOpenID(msgType, d.Author, appID, ev.BotUserID)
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
	mentionLookup := make(map[string]wsMention, len(d.Mentions))
	for _, m := range d.Mentions {
		if id := strings.TrimSpace(m.ID); id != "" {
			mentionLookup[id] = m
		}
		if uid := strings.TrimSpace(m.UserOpenID); uid != "" {
			mentionLookup[uid] = m
		}
		if mid := strings.TrimSpace(m.MemberOpenID); mid != "" {
			mentionLookup[mid] = m
		}
		if isMentionBot(m, appID, ev.BotUserID) {
			mentioned = true
		}
	}

	parts, contentMentionsBot, err := convertContentParts(
		d.Content,
		trimLeadingSpace,
		appID,
		ev.BotUserID,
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
		RawMsgID:     rawMsgID,
		GroupOpenID:  groupOpenID,
		AuthorOpenID: authorOpenID,
		AuthorRole:   normalizeMemberRole(d.Author.MemberRole),
	}, true, nil
}

// convertNoticeEvent 将网关下发的群/好友通知事件转换为领域层 entity.Event。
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

func resolveAuthorOpenID(msgType string, author wsAuthor, appID, botUserID string) (openID string, selfEcho bool) {
	switch msgType {
	case "group":
		openID = firstNonEmpty(author.MemberOpenID, author.ID, author.UserOpenID)
	case "private":
		openID = firstNonEmpty(author.UserOpenID, author.ID, author.MemberOpenID)
	default:
		openID = firstNonEmpty(author.ID, author.UserOpenID, author.MemberOpenID)
	}
	if openID != "" && isBotIdentity(openID, appID, botUserID) {
		return "", true
	}
	return openID, false
}

func isMentionBot(m wsMention, appID, botUserID string) bool {
	return isBotIdentity(m.ID, appID, botUserID) ||
		isBotIdentity(m.UserOpenID, appID, botUserID) ||
		isBotIdentity(m.MemberOpenID, appID, botUserID)
}

// isBotIdentity 判断候选平台 ID 是否命中机器人自身（兼容 cfg.QQBot.AppID 与 READY.user.id 双标识）。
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
	appID, botUserID string,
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
		m, hasMention := mentionLookup[target]
		switch {
		case isBotIdentity(target, appID, botUserID) || (hasMention && isMentionBot(m, appID, botUserID)):
			mentionedBot = true
			// 若 @bot 位于消息最前面（之前未产生有效内容段），移除其自身并同时剥离紧随其后的单个/连续水平空白。
			if len(parts) == 0 && !strippedLeadingBotAt {
				stripNextLeadingSpace = true
				strippedLeadingBotAt = true
			}
		case strings.EqualFold(target, "everyone") || strings.EqualFold(target, "all"):
			parts = append(parts, entity.ContentPart{Type: entity.PartTypeAt, Text: "[@全体]"})
			stripNextLeadingSpace = false
		default:
			targetOpenID := target
			if hasMention {
				if resolved := firstNonEmpty(m.MemberOpenID, m.UserOpenID, m.ID); resolved != "" {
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
