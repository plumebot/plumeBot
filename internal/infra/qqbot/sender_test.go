package qqbot

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"plumebot/internal/domain/entity"
)

func newTestOpenAPIClient(t *testing.T, handler http.Handler) (*OpenAPIClient, *IDMap) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"access_token":"tok-sender-test","expires_in":7200}`)
	})
	mux.Handle("/", handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	ts, err := NewTokenSource("app-sender", "sec-sender", TokenSourceOptions{
		TokenURL:   srv.URL + "/token",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	api, err := NewOpenAPIClient("app-sender", ts, OpenAPIOptions{
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	idmap, err := OpenIDMap(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = idmap.Close() })
	return api, idmap
}

func TestSenderPassiveGroupMsgIDSeqAndAtOmitted(t *testing.T) {
	var mu sync.Mutex
	var sent []sendMessageRequest

	mux := http.NewServeMux()
	mux.HandleFunc("/v2/groups/GRP_OPEN_1/messages", func(w http.ResponseWriter, r *http.Request) {
		var req sendMessageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		sent = append(sent, req)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"out-1"}`)
	})

	api, idmap := newTestOpenAPIClient(t, mux)
	grpShort, _ := idmap.ResolveOrCreate(IDKindGroup, "GRP_OPEN_1")
	u1Short, _ := idmap.ResolveOrCreate(IDKindUser, "OPEN_U1")
	u2Short, _ := idmap.ResolveOrCreate(IDKindUser, "OPEN_U2")

	sender := newEventSender(api, idmap, nil, convertedMessage{
		Message: entity.Message{
			MessageType: "group",
			GroupID:     grpShort,
			UserID:      u1Short,
		},
		RawMsgID:     "IN_MSG_999",
		GroupOpenID:  "GRP_OPEN_1",
		AuthorOpenID: "OPEN_U1",
	})

	// 群聊 msg_type=0 纯文本不拼接任何 <@openid>（含 At="sender" 与 SegmentKindAt）。
	segs := []entity.Segment{
		{Kind: entity.SegmentKindAt, Target: "all"},
		{Kind: entity.SegmentKindAt, Target: u1Short},
		{Kind: entity.SegmentKindAt, Target: u2Short},
		{Kind: entity.SegmentKindText, Text: " 集合啦"},
	}
	for i := 0; i < 35; i++ {
		uid, err := idmap.ResolveOrCreate(IDKindUser, fmt.Sprintf("EXTRA_OPEN_%d", i))
		if err != nil {
			t.Fatal(err)
		}
		segs = append(segs, entity.Segment{Kind: entity.SegmentKindAt, Target: uid})
	}

	if err := sender.Send(context.Background(), entity.Reply{
		At:       "sender",
		Segments: segs,
	}); err != nil {
		t.Fatalf("first Send failed: %v", err)
	}

	// 指定其他成员的群聊消息级 At 也应忽略，不向正文拼接 <@openid>。
	if err := sender.Send(context.Background(), entity.Reply{
		At:       u2Short,
		Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: "通知"}},
	}); err != nil {
		t.Fatalf("custom At Send failed: %v", err)
	}

	// 仅含 SegmentKindAt 的群聊回复无实质可发送内容，应报错拒绝发送。
	if err := sender.Send(context.Background(), entity.Reply{
		Segments: []entity.Segment{{Kind: entity.SegmentKindAt, Target: u2Short}},
	}); err == nil {
		t.Fatal("expected error when group reply contains only SegmentKindAt")
	}

	// 并发再发两条，验证 msg_seq 原子递增绝不碰撞。
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if err := sender.Send(context.Background(), entity.Reply{
				Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: "追加" + strconv.Itoa(idx)}},
			}); err != nil {
				t.Errorf("concurrent Send failed: %v", err)
			}
		}(i)
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 4 {
		t.Fatalf("expected 4 sent requests, got %d", len(sent))
	}
	first := sent[0]
	if first.MsgID != "IN_MSG_999" || first.MsgSeq != 1 {
		t.Fatalf("unexpected msg_id/msg_seq on first reply: %+v", first)
	}
	if first.Content != " 集合啦" {
		t.Fatalf("unexpected group reply content: %q", first.Content)
	}
	for _, forbidden := range []string{"<@", "OPEN_U1", "OPEN_U2", "EXTRA_OPEN_", "all"} {
		if strings.Contains(first.Content, forbidden) {
			t.Fatalf("group reply should not contain %q, content=%q", forbidden, first.Content)
		}
	}

	second := sent[1]
	if second.Content != "通知" || strings.Contains(second.Content, "<@") || strings.Contains(second.Content, "OPEN_U2") {
		t.Fatalf("custom At group reply should omit <@openid>, got %q", second.Content)
	}

	seqs := map[int]bool{}
	for _, r := range sent {
		if r.MsgID != "IN_MSG_999" {
			t.Fatalf("missing msg_id on %+v", r)
		}
		seqs[r.MsgSeq] = true
	}
	if !seqs[1] || !seqs[2] || !seqs[3] || !seqs[4] {
		t.Fatalf("expected atomic sequences {1,2,3,4}, got %+v", seqs)
	}
}

func TestSenderPrivateAtDegradeAndMediaUploadAndURLRetry(t *testing.T) {
	var mu sync.Mutex
	var fileReqs []uploadFileRequest
	var msgReqs []sendMessageRequest
	urlMsgAttempts := 0

	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("fake-png-bytes"))
	}))
	t.Cleanup(imgSrv.Close)

	mux := http.NewServeMux()
	mux.HandleFunc("/v2/users/C2C_OPEN_1/files", func(w http.ResponseWriter, r *http.Request) {
		var req uploadFileRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		fileReqs = append(fileReqs, req)
		idx := len(fileReqs)
		mu.Unlock()
		// 首次 URL 直传模拟平台拒绝，验证回退本地拉取 base64 重试。
		if idx == 1 && req.URL != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"code":400,"message":"url fetch failed"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"file_info":"FILE_INFO_%d","ttl":3600}`, idx)
	})
	mux.HandleFunc("/v2/users/C2C_OPEN_1/messages", func(w http.ResponseWriter, r *http.Request) {
		var req sendMessageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		msgReqs = append(msgReqs, req)
		if req.MsgType == msgTypeText {
			urlMsgAttempts++
			attempt := urlMsgAttempts
			mu.Unlock()
			if attempt == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprint(w, `{"code":304023,"message":"url not allowed"}`)
				return
			}
		} else {
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"c2c-out"}`)
	})

	api, idmap := newTestOpenAPIClient(t, mux)
	uShort, _ := idmap.ResolveOrCreate(IDKindUser, "C2C_OPEN_1")
	localImg := filepath.Join(t.TempDir(), "local.png")
	if err := os.WriteFile(localImg, []byte("local-img-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}

	sender := newEventSender(api, idmap, imgSrv.Client(), convertedMessage{
		Message: entity.Message{
			MessageType: "private",
			UserID:      uShort,
		},
		RawMsgID:     "IN_C2C_1",
		AuthorOpenID: "C2C_OPEN_1",
	})

	rawB64 := base64.StdEncoding.EncodeToString([]byte("b64-img-bytes"))
	privateSegs := []entity.Segment{
		{Kind: entity.SegmentKindText, Text: "看图："},
		{Kind: entity.SegmentKindImage, Image: &entity.ImageRef{Source: entity.ImageSourceURL, Value: imgSrv.URL + "/a.png"}},
		{Kind: entity.SegmentKindImage, Image: &entity.ImageRef{Source: entity.ImageSourcePath, Value: localImg}},
		{Kind: entity.SegmentKindImage, Image: &entity.ImageRef{Source: entity.ImageSourceBase64, Value: "base64://" + rawB64}},
		{Kind: entity.SegmentKindAt, Target: "80000000099"},
		{Kind: entity.SegmentKindAt, Target: "80000000099"}, // 私聊去重
		{Kind: entity.SegmentKindAt, Target: "not-a-uid"},   // 非法私聊 target 应忽略
	}
	for i := 0; i < 35; i++ {
		privateSegs = append(privateSegs, entity.Segment{
			Kind:   entity.SegmentKindAt,
			Target: strconv.FormatInt(80000000100+int64(i), 10),
		})
	}
	privateSegs = append(privateSegs, entity.Segment{Kind: entity.SegmentKindText, Text: " 访问 https://example.com/a.html <@C2C_OPEN_1>"})

	err := sender.Send(context.Background(), entity.Reply{
		At:       "sender", // 私聊忽略消息级 At
		Segments: privateSegs,
	})
	if err != nil {
		t.Fatalf("C2C Send failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	// 上传：URL(失败1次) + URL回退base64(成功) + Path + Base64 = 4 次。
	if len(fileReqs) != 4 {
		t.Fatalf("expected 4 file upload attempts, got %d", len(fileReqs))
	}
	if fileReqs[1].FileData != base64.StdEncoding.EncodeToString([]byte("fake-png-bytes")) {
		t.Fatalf("expected URL fallback to upload base64 bytes, got %+v", fileReqs[1])
	}
	if fileReqs[2].FileData != base64.StdEncoding.EncodeToString([]byte("local-img-bytes")) {
		t.Fatalf("unexpected local file upload payload: %+v", fileReqs[2])
	}
	if fileReqs[3].FileData != rawB64 {
		t.Fatalf("unexpected base64 upload payload: %+v", fileReqs[3])
	}

	// 消息：3 张图(msg_type=7) + 1 次外链被拦截(msg_seq=4) + 1 次脱敏重试(msg_seq=5) = 5 条请求。
	if len(msgReqs) != 5 {
		t.Fatalf("expected 5 message requests, got %d: %+v", len(msgReqs), msgReqs)
	}
	if msgReqs[0].MsgType != msgTypeMedia || msgReqs[0].Content != "看图：" || msgReqs[0].Media == nil || msgReqs[0].Media.FileInfo != "FILE_INFO_2" {
		t.Fatalf("unexpected first media message: %+v", msgReqs[0])
	}
	finalMsg := msgReqs[4]
	if finalMsg.MsgSeq != 5 || finalMsg.MsgID != "IN_C2C_1" {
		t.Fatalf("retry should increment msg_seq to 5, got %+v", finalMsg)
	}
	if strings.Count(finalMsg.Content, "@80000000099") != 1 ||
		strings.Count(finalMsg.Content, "@80000000") != maxAtSegments ||
		strings.Contains(finalMsg.Content, "not-a-uid") ||
		!strings.Contains(finalMsg.Content, "https://example．com/a．html") ||
		!strings.Contains(finalMsg.Content, "<@C2C_OPEN_1>") {
		t.Fatalf("unexpected sanitized private content: %q", finalMsg.Content)
	}
}

func TestSessionSenderProactiveAndGuardReject(t *testing.T) {
	var mu sync.Mutex
	var got []sendMessageRequest

	mux := http.NewServeMux()
	mux.HandleFunc("/v2/groups/GRP_PROACTIVE/messages", func(w http.ResponseWriter, r *http.Request) {
		var req sendMessageRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		got = append(got, req)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"pro-1"}`)
	})

	api, idmap := newTestOpenAPIClient(t, mux)
	grpShort, _ := idmap.ResolveOrCreate(IDKindGroup, "GRP_PROACTIVE")
	usrShort, _ := idmap.ResolveOrCreate(IDKindUser, "USR_PROACTIVE")

	// 合法 qqbot 映射的主动群发：成功且不携带 msg_id / msg_seq。
	sOK := &qqSessionSender{
		api:     api,
		idmap:   idmap,
		session: entity.Session{GroupID: grpShort, UserID: usrShort},
	}
	if err := sOK.Send(context.Background(), entity.Reply{
		At:       "sender",
		Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: "早安"}},
	}); err != nil {
		t.Fatalf("proactive Send failed: %v", err)
	}

	mu.Lock()
	if len(got) != 1 || got[0].MsgID != "" || got[0].MsgSeq != 0 || got[0].Content != "早安" {
		mu.Unlock()
		t.Fatalf("unexpected proactive payload: %+v", got)
	}
	mu.Unlock()

	// 未映射的旧平台真实 QQ 号：安全拒绝，绝不误发 HTTP 请求。
	for _, badSess := range []entity.Session{
		{GroupID: "123456789", UserID: "10001"},
		{UserID: "10001"},
		{},
	} {
		sBad := &qqSessionSender{api: api, idmap: idmap, session: badSess}
		if err := sBad.Send(context.Background(), entity.Reply{
			Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: "hi"}},
		}); err == nil {
			t.Fatalf("unmapped session %+v should be rejected", badSess)
		}
	}
}

func TestSenderBareDomainSanitizeAndMentionPreserved(t *testing.T) {
	var mu sync.Mutex
	var attempts []sendMessageRequest

	mux := http.NewServeMux()
	mux.HandleFunc("/v2/groups/GRP_BARE_1/messages", func(w http.ResponseWriter, r *http.Request) {
		var req sendMessageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		attempts = append(attempts, req)
		n := len(attempts)
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"code":304023,"message":"url not allowed"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"bare-ok"}`)
	})

	api, idmap := newTestOpenAPIClient(t, mux)
	grpShort, _ := idmap.ResolveOrCreate(IDKindGroup, "GRP_BARE_1")
	u1Short, _ := idmap.ResolveOrCreate(IDKindUser, "OPEN_U1")

	sender := newEventSender(api, idmap, nil, convertedMessage{
		Message: entity.Message{
			MessageType: "group",
			GroupID:     grpShort,
			UserID:      u1Short,
		},
		RawMsgID:     "IN_BARE_1",
		GroupOpenID:  "GRP_BARE_1",
		AuthorOpenID: "OPEN_U1",
	})

	err := sender.Send(context.Background(), entity.Reply{
		Segments: []entity.Segment{
			{Kind: entity.SegmentKindText, Text: "请访问 github.com/plumebot/sdk 或 WWW.Example.COM，版本 3.14 "},
			{Kind: entity.SegmentKindAt, Target: u1Short},
		},
	})
	if err != nil {
		t.Fatalf("Send with bare domain retry failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(attempts) != 2 {
		t.Fatalf("expected 2 attempts (initial + sanitized retry), got %d", len(attempts))
	}
	retry := attempts[1]
	if retry.MsgSeq != 2 {
		t.Fatalf("expected retry MsgSeq=2, got %d", retry.MsgSeq)
	}
	if !strings.Contains(retry.Content, "github．com/plumebot/sdk") ||
		!strings.Contains(retry.Content, "WWW．Example．COM") ||
		!strings.Contains(retry.Content, "3.14") ||
		strings.Contains(retry.Content, "<@") ||
		strings.Contains(retry.Content, "OPEN_U1") {
		t.Fatalf("unexpected sanitized bare domain content: %q", retry.Content)
	}
	// 同时验证 <@openid.with.dot> 标签内含点号也不被误脱敏。
	if got := sanitizeBlockedURLs("看 <@user.dot.id> 访问 api.example.org/v1"); got != "看 <@user.dot.id> 访问 api．example．org/v1" {
		t.Fatalf("mention tag with dots should be preserved, got %q", got)
	}
}

func TestSenderUppercaseImageURLAndNoFallbackOn403And429(t *testing.T) {
	var imgFetchCount atomic.Int32
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		imgFetchCount.Add(1)
		_, _ = w.Write([]byte("img-bytes"))
	}))
	t.Cleanup(imgSrv.Close)

	var fileStatus atomic.Int32
	var fileCode atomic.Int32
	var lastFileReq uploadFileRequest
	var mu sync.Mutex

	fileStatus.Store(http.StatusOK)

	mux := http.NewServeMux()
	mux.HandleFunc("/v2/users/C2C_IMG_1/files", func(w http.ResponseWriter, r *http.Request) {
		var req uploadFileRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		lastFileReq = req
		mu.Unlock()
		st := int(fileStatus.Load())
		if st != http.StatusOK {
			w.WriteHeader(st)
			_, _ = fmt.Fprintf(w, `{"code":%d,"message":"rejected"}`, fileCode.Load())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"file_info":"INFO_UPPER","ttl":3600}`)
	})
	mux.HandleFunc("/v2/users/C2C_IMG_1/messages", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"img-ok"}`)
	})

	api, idmap := newTestOpenAPIClient(t, mux)
	uShort, _ := idmap.ResolveOrCreate(IDKindUser, "C2C_IMG_1")
	sender := newEventSender(api, idmap, imgSrv.Client(), convertedMessage{
		Message:      entity.Message{MessageType: "private", UserID: uShort},
		RawMsgID:     "IN_IMG_1",
		AuthorOpenID: "C2C_IMG_1",
	})

	upperURL := "HTTPS://" + strings.TrimPrefix(imgSrv.URL, "http://") + "/a.png"
	// 先验证大写协议头归一化为小写并直传成功（注意 imgSrv 是 http，仅测试 URL 字符串归一直传）。
	if err := sender.Send(context.Background(), entity.Reply{
		Segments: []entity.Segment{{
			Kind:  entity.SegmentKindImage,
			Image: &entity.ImageRef{Source: entity.ImageSourceURL, Value: upperURL},
		}},
	}); err != nil {
		t.Fatalf("uppercase HTTPS image URL send failed: %v", err)
	}
	mu.Lock()
	gotURL := lastFileReq.URL
	mu.Unlock()
	if !strings.HasPrefix(gotURL, "https://") {
		t.Fatalf("expected normalized lowercase https:// prefix, got %q", gotURL)
	}

	// 验证 403 (code=11253) 与 429 均不触发本地图片拉取回退。
	httpURL := imgSrv.URL + "/a.png"
	for _, tc := range []struct {
		name   string
		status int
		code   int
	}{
		{name: "403_no_permission", status: http.StatusForbidden, code: errCodeNoPermission},
		{name: "429_rate_limited", status: http.StatusTooManyRequests, code: 100001},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := imgFetchCount.Load()
			fileStatus.Store(int32(tc.status))
			fileCode.Store(int32(tc.code))
			err := sender.Send(context.Background(), entity.Reply{
				Segments: []entity.Segment{{
					Kind:  entity.SegmentKindImage,
					Image: &entity.ImageRef{Source: entity.ImageSourceURL, Value: httpURL},
				}},
			})
			if err == nil {
				t.Fatalf("expected error on %s", tc.name)
			}
			if imgFetchCount.Load() != before {
				t.Fatalf("%s should NOT trigger local image fetch fallback", tc.name)
			}
		})
	}
}

func TestSenderMarkdownNativeAndKeyboard(t *testing.T) {
	var mu sync.Mutex
	var sent []sendMessageRequest

	mux := http.NewServeMux()
	mux.HandleFunc("/v2/groups/GRP_MD_1/messages", func(w http.ResponseWriter, r *http.Request) {
		var req sendMessageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		sent = append(sent, req)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"md-out-1"}`)
	})

	api, idmap := newTestOpenAPIClient(t, mux)
	grpShort, _ := idmap.ResolveOrCreate(IDKindGroup, "GRP_MD_1")
	uShort, _ := idmap.ResolveOrCreate(IDKindUser, "OPEN_PERM_USER")

	sender := newEventSender(api, idmap, nil, convertedMessage{
		Message: entity.Message{
			MessageType: "group",
			GroupID:     grpShort,
			UserID:      uShort,
		},
		RawMsgID:     "IN_MD_1",
		GroupOpenID:  "GRP_MD_1",
		AuthorOpenID: "OPEN_PERM_USER",
	})

	err := sender.Send(context.Background(), entity.Reply{
		Segments: []entity.Segment{{
			Kind: entity.SegmentKindMarkdown,
			Markdown: &entity.MarkdownPayload{
				Content: "**标题**\n内容",
				Keyboard: &entity.KeyboardPayload{
					Rows: []entity.KeyboardRow{{
						Buttons: []entity.KeyboardButton{
							{
								ID:    "btn-cmd",
								Label: "查询",
								Style: entity.KeyboardStyleBlue,
								Action: entity.KeyboardAction{
									Type:  entity.KeyboardActionCommand,
									Data:  "/status",
									Enter: true,
									Reply: true,
								},
							},
							{
								ID:           "btn-user",
								Label:        "专属",
								VisitedLabel: "已点",
								Style:        entity.KeyboardStyleGray,
								Action: entity.KeyboardAction{
									Type: entity.KeyboardActionLink,
									Data: "https://example.com",
									Permission: &entity.KeyboardPermission{
										Type:           entity.KeyboardPermissionSpecifyUsers,
										SpecifyUserIDs: []string{uShort, "RAW_OPEN_FALLBACK"},
									},
									UnsupportTips: "请升级 QQ",
								},
							},
						},
					}},
				},
			},
		}},
	})
	if err != nil {
		t.Fatalf("Send native markdown failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 1 {
		t.Fatalf("expected 1 request, got %d", len(sent))
	}
	req := sent[0]
	if req.MsgType != msgTypeMarkdown || req.MsgID != "IN_MD_1" || req.MsgSeq != 1 {
		t.Fatalf("unexpected header fields: %+v", req)
	}
	if req.Markdown == nil || req.Markdown.Content != "**标题**\n内容" || req.Markdown.CustomTemplateID != "" {
		t.Fatalf("unexpected markdown payload: %+v", req.Markdown)
	}
	if req.Keyboard == nil || req.Keyboard.Content == nil || len(req.Keyboard.Content.Rows) != 1 {
		t.Fatalf("unexpected keyboard payload: %+v", req.Keyboard)
	}
	btns := req.Keyboard.Content.Rows[0].Buttons
	if len(btns) != 2 {
		t.Fatalf("expected 2 buttons, got %d", len(btns))
	}
	if btns[0].RenderData.VisitedLabel != "查询" || btns[0].Action.Permission.Type != int(entity.KeyboardPermissionAll) {
		t.Fatalf("btn[0] defaults mismatch: %+v", btns[0])
	}
	if !btns[0].Action.Enter || !btns[0].Action.Reply || btns[0].Action.Data != "/status" {
		t.Fatalf("btn[0] action mismatch: %+v", btns[0].Action)
	}
	if btns[1].RenderData.VisitedLabel != "已点" || btns[1].Action.UnsupportTips != "请升级 QQ" {
		t.Fatalf("btn[1] render/action mismatch: %+v", btns[1])
	}
	gotUsers := btns[1].Action.Permission.SpecifyUserIDs
	if len(gotUsers) != 2 || gotUsers[0] != "OPEN_PERM_USER" || gotUsers[1] != "RAW_OPEN_FALLBACK" {
		t.Fatalf("expected mapped openid and raw fallback, got %v", gotUsers)
	}
}

func TestSenderMarkdownTemplateAndTemplateKeyboard(t *testing.T) {
	var mu sync.Mutex
	var sent []sendMessageRequest

	mux := http.NewServeMux()
	mux.HandleFunc("/v2/groups/GRP_MD_TPL/messages", func(w http.ResponseWriter, r *http.Request) {
		var req sendMessageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		sent = append(sent, req)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"md-tpl-1"}`)
	})

	api, idmap := newTestOpenAPIClient(t, mux)
	grpShort, _ := idmap.ResolveOrCreate(IDKindGroup, "GRP_MD_TPL")

	sender := &qqSessionSender{
		api:     api,
		idmap:   idmap,
		session: entity.Session{GroupID: grpShort},
	}

	err := sender.Send(context.Background(), entity.Reply{
		Segments: []entity.Segment{{
			Kind: entity.SegmentKindMarkdown,
			Markdown: &entity.MarkdownPayload{
				TemplateID: "tpl_123",
				Params:     []entity.MarkdownParam{{Key: "title", Values: []string{"战绩"}}},
				Keyboard:   &entity.KeyboardPayload{TemplateID: "kb_456"},
			},
		}},
	})
	if err != nil {
		t.Fatalf("proactive template markdown Send failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 1 {
		t.Fatalf("expected 1 request, got %d", len(sent))
	}
	req := sent[0]
	if req.MsgType != msgTypeMarkdown || req.MsgID != "" || req.MsgSeq != 0 {
		t.Fatalf("unexpected proactive markdown header: %+v", req)
	}
	if req.Markdown == nil || req.Markdown.CustomTemplateID != "tpl_123" || len(req.Markdown.Params) != 1 || req.Markdown.Params[0].Key != "title" {
		t.Fatalf("unexpected template markdown: %+v", req.Markdown)
	}
	if req.Keyboard == nil || req.Keyboard.ID != "kb_456" || req.Keyboard.Content != nil {
		t.Fatalf("unexpected template keyboard: %+v", req.Keyboard)
	}
}

func TestSenderMarkdownMixedSegmentsAndURLRetry(t *testing.T) {
	var mu sync.Mutex
	var sent []sendMessageRequest
	mdAttempt := 0

	mux := http.NewServeMux()
	mux.HandleFunc("/v2/groups/GRP_MD_MIX/files", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"file_info":"IMG_INFO_1","ttl":3600}`)
	})
	mux.HandleFunc("/v2/groups/GRP_MD_MIX/messages", func(w http.ResponseWriter, r *http.Request) {
		var req sendMessageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		sent = append(sent, req)
		isMD := req.MsgType == msgTypeMarkdown
		if isMD {
			mdAttempt++
		}
		attempt := mdAttempt
		mu.Unlock()
		if isMD && attempt == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"code":304023,"message":"url not allowed"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"mix-ok"}`)
	})

	api, idmap := newTestOpenAPIClient(t, mux)
	grpShort, _ := idmap.ResolveOrCreate(IDKindGroup, "GRP_MD_MIX")
	uShort, _ := idmap.ResolveOrCreate(IDKindUser, "OPEN_MIX_U1")

	sender := newEventSender(api, idmap, nil, convertedMessage{
		Message:      entity.Message{MessageType: "group", GroupID: grpShort, UserID: uShort},
		RawMsgID:     "IN_MIX_1",
		GroupOpenID:  "GRP_MD_MIX",
		AuthorOpenID: "OPEN_MIX_U1",
	})

	err := sender.Send(context.Background(), entity.Reply{
		Segments: []entity.Segment{
			{Kind: entity.SegmentKindText, Text: "前导文本"},
			{Kind: entity.SegmentKindMarkdown, Markdown: &entity.MarkdownPayload{Content: "查看 https://example.com/report"}},
			{Kind: entity.SegmentKindImage, Image: &entity.ImageRef{Source: entity.ImageSourceBase64, Value: base64.StdEncoding.EncodeToString([]byte("img"))}},
		},
	})
	if err != nil {
		t.Fatalf("mixed markdown send failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	// 1. text(seq=1) 2. markdown failed(seq=2) 3. markdown sanitized retry(seq=3) 4. image(seq=4)
	if len(sent) != 4 {
		t.Fatalf("expected 4 requests, got %d: %+v", len(sent), sent)
	}
	if sent[0].MsgType != msgTypeText || sent[0].Content != "前导文本" || sent[0].MsgSeq != 1 {
		t.Fatalf("unexpected text item: %+v", sent[0])
	}
	if sent[1].MsgType != msgTypeMarkdown || sent[1].MsgSeq != 2 {
		t.Fatalf("unexpected first markdown item: %+v", sent[1])
	}
	if sent[2].MsgType != msgTypeMarkdown || sent[2].MsgSeq != 3 || !strings.Contains(sent[2].Markdown.Content, "https://example．com/report") {
		t.Fatalf("unexpected retried markdown item: %+v", sent[2])
	}
	if sent[3].MsgType != msgTypeMedia || sent[3].MsgSeq != 4 || sent[3].Media == nil || sent[3].Media.FileInfo != "IMG_INFO_1" {
		t.Fatalf("unexpected image item: %+v", sent[3])
	}
}
