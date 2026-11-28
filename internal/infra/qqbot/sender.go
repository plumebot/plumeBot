package qqbot

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/base64util"
	"plumebot/pkg/logger"
)

const (
	// maxAtSegments 与 onebot 对齐，限制单条回复最多包含 30 个 @ 段。
	maxAtSegments = 30
	// maxUploadImageBytes 限制单次上传至 QQ 官方富媒体接口的图片原始字节大小（10 MiB）。
	maxUploadImageBytes = 10 << 20

	msgTypeText  = 0
	msgTypeMedia = 7
)

// outboundURLRe 仅匹配 http/https URL（大小写不敏感，排除尖括号，避免误伤 <@openid> 协议提及标签）。
var outboundURLRe = regexp.MustCompile(`(?i)https?://[^\s<>"]+`)

// outboundMentionTagRe 匹配 <@openid> 协议提及标签，脱敏外链时原样保留。
var outboundMentionTagRe = regexp.MustCompile(`<@[^>]*>`)

// bareDomainRe 匹配常见裸域名及可选路径（TLD 要求纯字母，避免误伤 3.14 / v1.2 等版本号）。
var bareDomainRe = regexp.MustCompile(`(?i)\b(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,24}(?::\d{2,5})?(?:/[A-Za-z0-9._~:/?#\[\]@!$&'()*+,;=%-]*)?`)

type sendTarget struct {
	isGroup      bool
	targetOpenID string
	groupShortID string
	userShortID  string
	senderOpenID string
}

type outboundItem struct {
	text  string
	image *entity.ImageRef
}

type uploadFileRequest struct {
	FileType   int    `json:"file_type"`
	URL        string `json:"url,omitempty"`
	FileData   string `json:"file_data,omitempty"`
	SrvSendMsg bool   `json:"srv_send_msg"`
}

type uploadFileResponse struct {
	FileUUID string `json:"file_uuid"`
	FileInfo string `json:"file_info"`
	TTL      int    `json:"ttl"`
}

type mediaPayload struct {
	FileInfo string `json:"file_info"`
}

type sendMessageRequest struct {
	Content string        `json:"content,omitempty"`
	MsgType int           `json:"msg_type"`
	Media   *mediaPayload `json:"media,omitempty"`
	MsgID   string        `json:"msg_id,omitempty"`
	MsgSeq  int           `json:"msg_seq,omitempty"`
}

// qqBotSender 是事件级被动回复发送器（每个入站消息闭包持有独立 msg_id 与原子递增 msg_seq）。
type qqBotSender struct {
	api        *OpenAPIClient
	idmap      *IDMap
	httpClient *http.Client
	target     sendTarget
	msgID      string
	msgSeq     atomic.Int32
}

var _ domain.Sender = (*qqBotSender)(nil)

func newEventSender(api *OpenAPIClient, idmap *IDMap, httpClient *http.Client, conv convertedMessage) *qqBotSender {
	isGroup := conv.Message.MessageType == "group" && conv.GroupOpenID != ""
	targetOpenID := conv.AuthorOpenID
	if isGroup {
		targetOpenID = conv.GroupOpenID
	}
	return &qqBotSender{
		api:        api,
		idmap:      idmap,
		httpClient: httpClient,
		target: sendTarget{
			isGroup:      isGroup,
			targetOpenID: targetOpenID,
			groupShortID: conv.Message.GroupID,
			userShortID:  conv.Message.UserID,
			senderOpenID: conv.AuthorOpenID,
		},
		msgID: conv.RawMsgID,
	}
}

// Send 仅在发送瞬间拼装 <@openid>、msg_id+msg_seq 及两步法富媒体上传并投递到腾讯 OpenAPI v2。
func (s *qqBotSender) Send(ctx context.Context, r entity.Reply) error {
	if s == nil || s.api == nil {
		return errors.New("qqbot sender: 客户端未初始化")
	}
	if strings.TrimSpace(s.target.targetOpenID) == "" {
		return errors.New("qqbot sender: 缺少目标会话 openid")
	}
	return sendQQBotReply(ctx, s.api, s.idmap, s.httpClient, s.target, r, s.msgID, &s.msgSeq)
}

// qqSessionSender 是主动会话发送器（用于 PluginScheduler 定时计划到期回调，无 msg_id）。
// 发送前强校验目标 ID 必须能在 qqbot_idmap.db 中反查到对应的 qqbot openid，拦截非 qqbot 残留目标。
type qqSessionSender struct {
	api        *OpenAPIClient
	idmap      *IDMap
	httpClient *http.Client
	session    entity.Session
}

var _ domain.Sender = (*qqSessionSender)(nil)

func (s *qqSessionSender) Send(ctx context.Context, r entity.Reply) error {
	if s == nil || s.api == nil || s.idmap == nil {
		return errors.New("qqbot session sender: 连接器未就绪")
	}
	target, err := resolveSessionTarget(ctx, s.idmap, s.session)
	if err != nil {
		return err
	}
	return sendQQBotReply(ctx, s.api, s.idmap, s.httpClient, target, r, "", nil)
}

func resolveSessionTarget(ctx context.Context, idmap *IDMap, session entity.Session) (sendTarget, error) {
	l := logger.From(ctx)
	groupShort := strings.TrimSpace(session.GroupID)
	userShort := strings.TrimSpace(session.UserID)

	if groupShort != "" {
		kind, groupOpenID, ok := idmap.LookupOpenID(groupShort)
		if !ok || kind != IDKindGroup || groupOpenID == "" {
			l.Warn("QQBot 主动发送被拒绝：目标群号无有效 qqbot 映射",
				logger.S("group_id", groupShort),
				logger.S("user_id", userShort))
			return sendTarget{}, fmt.Errorf("qqbot sender: 群 ID %q 无有效 QQBot 映射（可能来自其他平台），拒绝发送", groupShort)
		}
		var senderOpenID string
		if userShort != "" {
			if uk, uoid, uok := idmap.LookupOpenID(userShort); uok && uk == IDKindUser {
				senderOpenID = uoid
			}
		}
		return sendTarget{
			isGroup:      true,
			targetOpenID: groupOpenID,
			groupShortID: groupShort,
			userShortID:  userShort,
			senderOpenID: senderOpenID,
		}, nil
	}

	if userShort == "" {
		l.Warn("QQBot 主动发送被拒绝：群 ID 与用户 ID 均为空")
		return sendTarget{}, errors.New("qqbot sender: 无效的目标会话（group_id 与 user_id 均为空）")
	}
	kind, userOpenID, ok := idmap.LookupOpenID(userShort)
	if !ok || kind != IDKindUser || userOpenID == "" {
		l.Warn("QQBot 主动发送被拒绝：目标用户无有效 qqbot 映射",
			logger.S("user_id", userShort))
		return sendTarget{}, fmt.Errorf("qqbot sender: 用户 ID %q 无有效 QQBot 映射（可能来自其他平台），拒绝发送", userShort)
	}
	return sendTarget{
		isGroup:      false,
		targetOpenID: userOpenID,
		userShortID:  userShort,
		senderOpenID: userOpenID,
	}, nil
}

func sendQQBotReply(
	ctx context.Context,
	api *OpenAPIClient,
	idmap *IDMap,
	httpClient *http.Client,
	target sendTarget,
	r entity.Reply,
	msgID string,
	seqCounter *atomic.Int32,
) error {
	if len(r.Segments) == 0 {
		return errors.New("回复载荷缺少内容段（Segments 为空）")
	}

	items, err := buildOutboundItems(ctx, idmap, target, r)
	if err != nil {
		return err
	}

	basePath := targetBasePath(target)
	msgPath := basePath + "/messages"
	filePath := basePath + "/files"

	for _, item := range items {
		req := sendMessageRequest{
			Content: item.text,
			MsgType: msgTypeText,
		}
		if item.image != nil {
			fileInfo, err := uploadQQBotImage(ctx, api, httpClient, filePath, item.image)
			if err != nil {
				return err
			}
			req.MsgType = msgTypeMedia
			req.Media = &mediaPayload{FileInfo: fileInfo}
		}
		if err := postMessageWithURLRetry(ctx, api, msgPath, req, msgID, seqCounter); err != nil {
			return err
		}
	}

	logger.From(ctx).Debug("回复已发送",
		logger.S("platform", entity.PlatformQQBot),
		logger.S("group_id", target.groupShortID),
		logger.S("user_id", target.userShortID),
		logger.I("items", len(items)))
	return nil
}

func buildOutboundItems(ctx context.Context, idmap *IDMap, target sendTarget, r entity.Reply) ([]outboundItem, error) {
	l := logger.From(ctx)
	var buf strings.Builder
	var items []outboundItem

	seenGroupAt := make(map[string]struct{})
	seenPrivateAt := make(map[string]struct{})

	if target.isGroup {
		switch strings.TrimSpace(r.At) {
		case "":
		case "sender":
			if target.senderOpenID != "" {
				buf.WriteString("<@")
				buf.WriteString(target.senderOpenID)
				buf.WriteString("> ")
				seenGroupAt[target.senderOpenID] = struct{}{}
			}
		default:
			if idmap != nil {
				if kind, openid, ok := idmap.LookupOpenID(r.At); ok && kind == IDKindUser && openid != "" {
					buf.WriteString("<@")
					buf.WriteString(openid)
					buf.WriteString("> ")
					seenGroupAt[openid] = struct{}{}
				}
			}
		}
	}

	atSegCount := 0
	droppedAt := 0

	for _, seg := range r.Segments {
		switch seg.Kind {
		case entity.SegmentKindText:
			buf.WriteString(seg.Text)
		case entity.SegmentKindFace:
			fmt.Fprintf(&buf, "[表情:%d]", seg.Face)
		case entity.SegmentKindImage:
			if seg.Image == nil {
				return nil, errors.New("qqbot sender: 图片段缺少 ImageRef")
			}
			items = append(items, outboundItem{
				text:  buf.String(),
				image: seg.Image,
			})
			buf.Reset()
		case entity.SegmentKindAt:
			rawTarget := strings.TrimSpace(seg.Target)
			if strings.EqualFold(rawTarget, "all") {
				l.Warn("QQBot 忽略非法的 at 全体目标")
				continue
			}
			if target.isGroup {
				if idmap == nil {
					l.Warn("QQBot 缺少 ID 映射表，忽略 at 段", logger.S("target", seg.Target))
					continue
				}
				kind, openid, ok := idmap.LookupOpenID(rawTarget)
				if !ok || kind != IDKindUser || openid == "" {
					l.Warn("QQBot 未找到 at 目标用户映射，已忽略", logger.S("target", seg.Target))
					continue
				}
				if _, dup := seenGroupAt[openid]; dup {
					continue
				}
				if atSegCount >= maxAtSegments {
					droppedAt++
					continue
				}
				seenGroupAt[openid] = struct{}{}
				atSegCount++
				buf.WriteString("<@")
				buf.WriteString(openid)
				buf.WriteByte('>')
			} else {
				uid, err := strconv.ParseInt(rawTarget, 10, 64)
				if err != nil || uid <= 0 {
					l.Warn("QQBot 忽略非法私聊 at 目标", logger.S("target", seg.Target))
					continue
				}
				normalized := strconv.FormatInt(uid, 10)
				if _, dup := seenPrivateAt[normalized]; dup {
					continue
				}
				if atSegCount >= maxAtSegments {
					droppedAt++
					continue
				}
				seenPrivateAt[normalized] = struct{}{}
				atSegCount++
				buf.WriteByte('@')
				buf.WriteString(normalized)
			}
		}
	}

	if droppedAt > 0 {
		l.Warn("QQBot 回复 at 段超出上限，已截断",
			logger.I("limit", maxAtSegments),
			logger.I("dropped", droppedAt))
	}

	if buf.Len() > 0 {
		items = append(items, outboundItem{text: buf.String()})
	}
	if len(items) == 0 {
		return nil, errors.New("回复载荷缺少可发送内容段")
	}
	return items, nil
}

func targetBasePath(target sendTarget) string {
	escaped := url.PathEscape(target.targetOpenID)
	if target.isGroup {
		return "/v2/groups/" + escaped
	}
	return "/v2/users/" + escaped
}

func uploadQQBotImage(
	ctx context.Context,
	api *OpenAPIClient,
	httpClient *http.Client,
	filePath string,
	ref *entity.ImageRef,
) (string, error) {
	if ref == nil {
		return "", errors.New("qqbot sender: 图片引用不能为空")
	}

	var req uploadFileRequest
	switch ref.Source {
	case entity.ImageSourceURL:
		u := strings.TrimSpace(ref.Value)
		switch {
		case len(u) >= 7 && strings.EqualFold(u[:7], "http://"):
			u = "http://" + u[7:]
		case len(u) >= 8 && strings.EqualFold(u[:8], "https://"):
			u = "https://" + u[8:]
		default:
			return "", fmt.Errorf("qqbot sender: 非法的图片 URL %q", ref.Value)
		}
		req = uploadFileRequest{FileType: 1, URL: u, SrvSendMsg: false}
	case entity.ImageSourcePath:
		raw, err := readLimitedFile(ref.Value, maxUploadImageBytes)
		if err != nil {
			return "", fmt.Errorf("qqbot sender: 读取本地图片失败: %w", err)
		}
		req = uploadFileRequest{
			FileType:   1,
			FileData:   base64.StdEncoding.EncodeToString(raw),
			SrvSendMsg: false,
		}
	case entity.ImageSourceBase64:
		encoded := stripBase64ImagePrefix(ref.Value)
		if base64.StdEncoding.DecodedLen(len(encoded)) > maxUploadImageBytes+4 {
			return "", fmt.Errorf("qqbot sender: base64 图片超过大小上限 %d 字节", maxUploadImageBytes)
		}
		raw, err := base64util.Decode(encoded)
		if err != nil {
			return "", fmt.Errorf("qqbot sender: 解码 base64 图片失败: %w", err)
		}
		if len(raw) == 0 {
			return "", errors.New("qqbot sender: base64 图片内容为空")
		}
		if len(raw) > maxUploadImageBytes {
			return "", fmt.Errorf("qqbot sender: base64 图片超过大小上限 %d 字节", maxUploadImageBytes)
		}
		req = uploadFileRequest{
			FileType:   1,
			FileData:   base64.StdEncoding.EncodeToString(raw),
			SrvSendMsg: false,
		}
	default:
		return "", fmt.Errorf("qqbot sender: 不支持的图片来源类型 %q", ref.Source)
	}

	var resp uploadFileResponse
	err := api.Post(ctx, filePath, req, &resp)
	if err != nil && ref.Source == entity.ImageSourceURL && httpClient != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && shouldFallbackImageFetch(apiErr) {
			if raw, ferr := fetchLimitedHTTPBytes(ctx, httpClient, req.URL, maxUploadImageBytes); ferr == nil && len(raw) > 0 {
				logger.From(ctx).Debug("QQBot 外链图片直传失败，回退为本地拉取 base64 上传",
					logger.I("bytes", len(raw)),
					logger.I("code", apiErr.Code))
				fallbackReq := uploadFileRequest{
					FileType:   1,
					FileData:   base64.StdEncoding.EncodeToString(raw),
					SrvSendMsg: false,
				}
				resp = uploadFileResponse{}
				err = api.Post(ctx, filePath, fallbackReq, &resp)
			}
		}
	}
	if err != nil {
		return "", fmt.Errorf("qqbot sender: 上传富媒体图片失败: %w", err)
	}
	fileInfo := strings.TrimSpace(resp.FileInfo)
	if fileInfo == "" {
		return "", errors.New("qqbot sender: 上传富媒体接口未返回 file_info")
	}
	return fileInfo, nil
}

func postMessageWithURLRetry(
	ctx context.Context,
	api *OpenAPIClient,
	msgPath string,
	req sendMessageRequest,
	msgID string,
	seqCounter *atomic.Int32,
) error {
	if msgID != "" {
		req.MsgID = msgID
		if seqCounter != nil {
			req.MsgSeq = int(seqCounter.Add(1))
		} else {
			req.MsgSeq = 1
		}
	}

	err := api.Post(ctx, msgPath, req, nil)
	if err == nil {
		return nil
	}

	var apiErr *APIError
	if errors.As(err, &apiErr) && req.Content != "" && isURLBlockedAPIError(apiErr) {
		sanitized := sanitizeBlockedURLs(req.Content)
		if sanitized != req.Content {
			logger.From(ctx).Warn("QQBot 命中未备案外链风控限制，脱敏点号后自动重试发送",
				logger.I("code", apiErr.Code),
				logger.S("trace_id", apiErr.TraceID))
			req.Content = sanitized
			if msgID != "" && seqCounter != nil {
				req.MsgSeq = int(seqCounter.Add(1))
			}
			if retryErr := api.Post(ctx, msgPath, req, nil); retryErr == nil {
				return nil
			} else {
				return retryErr
			}
		}
	}
	return err
}

func isURLBlockedAPIError(err *APIError) bool {
	if err == nil {
		return false
	}
	switch err.Code {
	case 304023, 304024, 304003, 304004:
		return true
	}
	lower := strings.ToLower(err.Message)
	for _, kw := range []string{"url", "链接", "域名", "外链", "安全域名", "未备案"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// sanitizeBlockedURLs 仅脱敏普通文本中的 http/https 外链与裸域名点号（替换为全角点 ．），原样保留 <@openid> 标签。
func sanitizeBlockedURLs(text string) string {
	locs := outboundMentionTagRe.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return sanitizePlainTextURLs(text)
	}
	var sb strings.Builder
	sb.Grow(len(text))
	last := 0
	for _, loc := range locs {
		if loc[0] > last {
			sb.WriteString(sanitizePlainTextURLs(text[last:loc[0]]))
		}
		sb.WriteString(text[loc[0]:loc[1]])
		last = loc[1]
	}
	if last < len(text) {
		sb.WriteString(sanitizePlainTextURLs(text[last:]))
	}
	return sb.String()
}

func sanitizePlainTextURLs(segment string) string {
	out := outboundURLRe.ReplaceAllStringFunc(segment, func(u string) string {
		if strings.ContainsRune(u, '.') {
			return strings.ReplaceAll(u, ".", "．")
		}
		if idx := strings.Index(u, "://"); idx >= 0 {
			return u[:idx+3] + "\u200b" + u[idx+3:]
		}
		return u
	})
	return bareDomainRe.ReplaceAllStringFunc(out, func(u string) string {
		return strings.ReplaceAll(u, ".", "．")
	})
}

func shouldFallbackImageFetch(apiErr *APIError) bool {
	if apiErr == nil || apiErr.Code == errCodeNoPermission {
		return false
	}
	switch apiErr.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests:
		return false
	default:
		return true
	}
}

func stripBase64ImagePrefix(v string) string {
	s := strings.TrimSpace(v)
	if strings.HasPrefix(s, "base64://") {
		return strings.TrimPrefix(s, "base64://")
	}
	if strings.HasPrefix(s, "data:") {
		if idx := strings.Index(s, ";base64,"); idx >= 0 {
			return s[idx+len(";base64,"):]
		}
	}
	return s
}

func readLimitedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("文件超过大小上限 %d 字节", maxBytes)
	}
	if len(data) == 0 {
		return nil, errors.New("文件内容为空")
	}
	return data, nil
}

func fetchLimitedHTTPBytes(ctx context.Context, client *http.Client, rawURL string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("响应体超过大小上限 %d 字节", maxBytes)
	}
	return data, nil
}
