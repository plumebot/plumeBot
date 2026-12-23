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

	"plumebot/internal/domain/entity"
	"plumebot/pkg/base64util"
	"plumebot/pkg/logger"
)

const (
	maxAtSegments       = 30
	maxUploadImageBytes = 10 << 20 // 10 MiB

	msgTypeText     = 0
	msgTypeMarkdown = 2
	msgTypeMedia    = 7
)

var (
	outboundURLRe        = regexp.MustCompile(`(?i)https?://[^\s<>"]+`)
	outboundMentionTagRe = regexp.MustCompile(`<@[^>]*>`)
	// 要求纯字母 TLD，避免误伤版本号。
	bareDomainRe = regexp.MustCompile(`(?i)\b(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,24}(?::\d{2,5})?(?:/[A-Za-z0-9._~:/?#\[\]@!$&'()*+,;=%-]*)?`)
)

type sendTarget struct {
	isGroup      bool
	targetOpenID string
	groupShortID string
	userShortID  string
}

type outboundItem struct {
	text     string
	image    *entity.ImageRef
	markdown *entity.MarkdownPayload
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

type markdownParamRequest struct {
	Key    string   `json:"key"`
	Values []string `json:"values"`
}

type markdownRequest struct {
	Content          string                 `json:"content,omitempty"`
	CustomTemplateID string                 `json:"custom_template_id,omitempty"`
	Params           []markdownParamRequest `json:"params,omitempty"`
}

type keyboardRequest struct {
	ID      string                  `json:"id,omitempty"`
	Content *keyboardContentRequest `json:"content,omitempty"`
}

type keyboardContentRequest struct {
	Rows []keyboardRowRequest `json:"rows"`
}

type keyboardRowRequest struct {
	Buttons []keyboardButtonRequest `json:"buttons"`
}

type keyboardButtonRequest struct {
	ID         string                    `json:"id,omitempty"`
	RenderData keyboardRenderDataRequest `json:"render_data"`
	Action     keyboardActionRequest     `json:"action"`
}

type keyboardRenderDataRequest struct {
	Label        string `json:"label"`
	VisitedLabel string `json:"visited_label"`
	Style        int    `json:"style"`
}

type keyboardActionRequest struct {
	Type          int                       `json:"type"`
	Permission    keyboardPermissionRequest `json:"permission"`
	Data          string                    `json:"data"`
	Reply         bool                      `json:"reply,omitempty"`
	Enter         bool                      `json:"enter,omitempty"`
	UnsupportTips string                    `json:"unsupport_tips,omitempty"`
}

type keyboardPermissionRequest struct {
	Type           int      `json:"type"`
	SpecifyUserIDs []string `json:"specify_user_ids,omitempty"`
	SpecifyRoleIDs []string `json:"specify_role_ids,omitempty"`
}

type sendMessageRequest struct {
	Content  string           `json:"content,omitempty"`
	MsgType  int              `json:"msg_type"`
	Markdown *markdownRequest `json:"markdown,omitempty"`
	Keyboard *keyboardRequest `json:"keyboard,omitempty"`
	Media    *mediaPayload    `json:"media,omitempty"`
	MsgID    string           `json:"msg_id,omitempty"`
	MsgSeq   int              `json:"msg_seq,omitempty"`
}

type qqBotSender struct {
	api        *OpenAPIClient
	idmap      *IDMap
	httpClient *http.Client
	target     sendTarget
	msgID      string
	msgSeq     atomic.Int32
}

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
		},
		msgID: conv.RawMsgID,
	}
}

// Send 组装被动回复并经 OpenAPI v2 投递。
func (s *qqBotSender) Send(ctx context.Context, r entity.Reply) error {
	if s == nil || s.api == nil {
		return errors.New("qqbot sender: 客户端未初始化")
	}
	if strings.TrimSpace(s.target.targetOpenID) == "" {
		return errors.New("qqbot sender: 缺少目标会话 openid")
	}
	return sendQQBotReply(ctx, s.api, s.idmap, s.httpClient, s.target, r, s.msgID, &s.msgSeq)
}

type qqSessionSender struct {
	api        *OpenAPIClient
	idmap      *IDMap
	httpClient *http.Client
	session    entity.Session
}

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
		return sendTarget{
			isGroup:      true,
			targetOpenID: groupOpenID,
			groupShortID: groupShort,
			userShortID:  userShort,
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

	items, err := buildOutboundItems(ctx, target, r, msgID != "")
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
		switch {
		case item.markdown != nil:
			mdReq, kbReq, err := buildQQBotMarkdown(idmap, item.markdown)
			if err != nil {
				return err
			}
			req = sendMessageRequest{
				MsgType:  msgTypeMarkdown,
				Markdown: mdReq,
				Keyboard: kbReq,
			}
		case item.image != nil:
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

func buildQQBotMarkdown(idmap *IDMap, md *entity.MarkdownPayload) (*markdownRequest, *keyboardRequest, error) {
	if md == nil {
		return nil, nil, errors.New("qqbot sender: markdown 段缺少 MarkdownPayload")
	}
	mdReq := &markdownRequest{}
	hasContent := strings.TrimSpace(md.Content) != ""
	templateID := strings.TrimSpace(md.TemplateID)
	hasTemplate := templateID != ""
	switch {
	case hasContent && hasTemplate:
		return nil, nil, errors.New("qqbot sender: markdown 的 Content 与 TemplateID 不能同时填写")
	case hasContent:
		mdReq.Content = md.Content
	case hasTemplate:
		mdReq.CustomTemplateID = templateID
		if len(md.Params) > 0 {
			params := make([]markdownParamRequest, 0, len(md.Params))
			for _, p := range md.Params {
				params = append(params, markdownParamRequest{
					Key:    strings.TrimSpace(p.Key),
					Values: p.Values,
				})
			}
			mdReq.Params = params
		}
	default:
		return nil, nil, errors.New("qqbot sender: markdown 的 Content 与 TemplateID 不能同时为空")
	}

	var kbReq *keyboardRequest
	if md.Keyboard != nil {
		var err error
		kbReq, err = buildQQBotKeyboard(idmap, md.Keyboard)
		if err != nil {
			return nil, nil, err
		}
	}
	return mdReq, kbReq, nil
}

func buildQQBotKeyboard(idmap *IDMap, kb *entity.KeyboardPayload) (*keyboardRequest, error) {
	if kb == nil {
		return nil, nil
	}
	if tplID := strings.TrimSpace(kb.TemplateID); tplID != "" {
		return &keyboardRequest{ID: tplID}, nil
	}
	if len(kb.Rows) == 0 {
		return nil, errors.New("qqbot sender: keyboard 的 TemplateID 与 Rows 不能同时为空")
	}
	rows := make([]keyboardRowRequest, 0, len(kb.Rows))
	for _, row := range kb.Rows {
		buttons := make([]keyboardButtonRequest, 0, len(row.Buttons))
		for _, btn := range row.Buttons {
			visited := btn.VisitedLabel
			if strings.TrimSpace(visited) == "" {
				visited = btn.Label
			}
			perm := keyboardPermissionRequest{Type: int(entity.KeyboardPermissionAll)}
			if btn.Action.Permission != nil {
				perm.Type = int(btn.Action.Permission.Type)
				switch btn.Action.Permission.Type {
				case entity.KeyboardPermissionSpecifyUsers:
					if len(btn.Action.Permission.SpecifyUserIDs) > 0 {
						ids := make([]string, 0, len(btn.Action.Permission.SpecifyUserIDs))
						for _, uid := range btn.Action.Permission.SpecifyUserIDs {
							mapped := strings.TrimSpace(uid)
							if idmap != nil && mapped != "" {
								if kind, openID, ok := idmap.LookupOpenID(mapped); ok && kind == IDKindUser && openID != "" {
									mapped = openID
								}
							}
							ids = append(ids, mapped)
						}
						perm.SpecifyUserIDs = ids
					}
				case entity.KeyboardPermissionSpecifyRoles:
					if len(btn.Action.Permission.SpecifyRoleIDs) > 0 {
						perm.SpecifyRoleIDs = append([]string(nil), btn.Action.Permission.SpecifyRoleIDs...)
					}
				}
			}
			buttons = append(buttons, keyboardButtonRequest{
				ID: btn.ID,
				RenderData: keyboardRenderDataRequest{
					Label:        btn.Label,
					VisitedLabel: visited,
					Style:        int(btn.Style),
				},
				Action: keyboardActionRequest{
					Type:          int(btn.Action.Type),
					Permission:    perm,
					Data:          btn.Action.Data,
					Reply:         btn.Action.Reply,
					Enter:         btn.Action.Enter,
					UnsupportTips: btn.Action.UnsupportTips,
				},
			})
		}
		rows = append(rows, keyboardRowRequest{Buttons: buttons})
	}
	return &keyboardRequest{Content: &keyboardContentRequest{Rows: rows}}, nil
}

func buildOutboundItems(ctx context.Context, target sendTarget, r entity.Reply, isPassive bool) ([]outboundItem, error) {
	l := logger.From(ctx)
	var buf strings.Builder
	var items []outboundItem

	seenPrivateAt := make(map[string]struct{})

	// QQ 官方群聊纯文本（msg_type=0）不解析正文中的 <@openid> 标签，会原样展示给用户；
	// 携带 msg_id 被动回复时平台已自动 @ 触发者，因此群聊下不再拼接任何 <@openid>。
	if target.isGroup {
		if atTarget := strings.TrimSpace(r.At); atTarget != "" && !(atTarget == "sender" && isPassive) {
			l.Warn("QQBot 群聊纯文本不支持自定义 at，已忽略消息级 at",
				logger.S("at", atTarget),
				logger.B("passive", isPassive))
		}
	}

	atSegCount := 0
	droppedAt := 0
	ignoredGroupAt := 0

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
		case entity.SegmentKindMarkdown:
			if seg.Markdown == nil {
				return nil, errors.New("qqbot sender: markdown 段缺少 MarkdownPayload")
			}
			if buf.Len() > 0 {
				items = append(items, outboundItem{text: buf.String()})
				buf.Reset()
			}
			items = append(items, outboundItem{markdown: seg.Markdown})
		case entity.SegmentKindAt:
			rawTarget := strings.TrimSpace(seg.Target)
			if strings.EqualFold(rawTarget, "all") {
				l.Warn("QQBot 忽略非法的 at 全体目标")
				continue
			}
			if target.isGroup {
				ignoredGroupAt++
				continue
			}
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

	if ignoredGroupAt > 0 {
		l.Warn("QQBot 群聊纯文本不支持 at 段，已忽略", logger.I("count", ignoredGroupAt))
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
	if errors.As(err, &apiErr) && isURLBlockedAPIError(apiErr) {
		switch {
		case req.Content != "":
			sanitized := sanitizeBlockedURLs(req.Content)
			if sanitized != req.Content {
				logger.From(ctx).Warn("QQBot 命中未备案外链风控限制，脱敏点号后自动重试发送",
					logger.I("code", apiErr.Code),
					logger.S("trace_id", apiErr.TraceID))
				req.Content = sanitized
				if msgID != "" && seqCounter != nil {
					req.MsgSeq = int(seqCounter.Add(1))
				}
				return api.Post(ctx, msgPath, req, nil)
			}
		case req.MsgType == msgTypeMarkdown && req.Markdown != nil && req.Markdown.Content != "":
			sanitized := sanitizeBlockedURLs(req.Markdown.Content)
			if sanitized != req.Markdown.Content {
				logger.From(ctx).Warn("QQBot Markdown 命中未备案外链风控限制，脱敏点号后自动重试发送",
					logger.I("code", apiErr.Code),
					logger.S("trace_id", apiErr.TraceID))
				mdCopy := *req.Markdown
				mdCopy.Content = sanitized
				req.Markdown = &mdCopy
				if msgID != "" && seqCounter != nil {
					req.MsgSeq = int(seqCounter.Add(1))
				}
				return api.Post(ctx, msgPath, req, nil)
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

// sanitizeBlockedURLs 替换外链与裸域名中的点号，保留 <@openid> 提及标签。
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
