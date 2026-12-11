package qqbot

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"plumebot/internal/domain/entity"
)

func TestConvertGroupAtAndGroupMessageEvents(t *testing.T) {
	idmap, err := OpenIDMap(t.TempDir())
	if err != nil {
		t.Fatalf("OpenIDMap failed: %v", err)
	}
	defer idmap.Close()

	appID := "102030405"
	botGatewayID := "gw-bot-999"

	t.Run("GROUP_AT_MESSAGE_CREATE_剥离前导空格与昵称优先和附件提取", func(t *testing.T) {
		raw := `{
			"id": "ROBOT1.0_MSG_001",
			"content": "  /help ping <@!member_b>",
			"timestamp": "2026-11-28T10:00:00+08:00",
			"group_openid": "GRP_OPEN_001",
			"author": {
				"id": "legacy-author",
				"member_openid": "USR_OPEN_A",
				"member_nickname": "群昵称小明",
				"username": "原始用户名",
				"member_role": "ADMIN"
			},
			"mentions": [
				{"id": "member_b", "member_openid": "USR_OPEN_B"}
			],
			"attachments": [
				{"content_type": "image/png; charset=utf-8", "url": "//cdn.qq.com/a.png"},
				{"content_type": "audio/silk", "url": "https://cdn.qq.com/a.silk"},
				{"content_type": "video/mp4", "url": "cdn.qq.com/v.mp4"},
				{"content_type": "application/pdf", "url": "https://cdn.qq.com/doc.pdf"}
			]
		}`
		conv, ok, err := convertMessageEvent(DispatchEvent{
			Type:      EventGroupAtMessageCreate,
			Data:      json.RawMessage(raw),
			BotUserID: botGatewayID,
		}, idmap, appID)
		if err != nil || !ok {
			t.Fatalf("convertMessageEvent failed: ok=%v err=%v", ok, err)
		}

		msg := conv.Message
		if msg.MessageType != "group" || !msg.Mentioned {
			t.Fatalf("unexpected msg type/mentioned: %+v", msg)
		}
		if msg.MessageID != "ROBOT1.0_MSG_001" || conv.RawMsgID != "ROBOT1.0_MSG_001" {
			t.Fatalf("unexpected message id: msg=%q raw=%q", msg.MessageID, conv.RawMsgID)
		}
		if !strings.HasPrefix(msg.GroupID, "800") || len(msg.GroupID) != 11 {
			t.Fatalf("GroupID should be 11-digit 800..., got %q", msg.GroupID)
		}
		if !strings.HasPrefix(msg.UserID, "800") || len(msg.UserID) != 11 {
			t.Fatalf("UserID should be 11-digit 800..., got %q", msg.UserID)
		}
		if msg.SenderName != "群昵称小明" {
			t.Fatalf("SenderName = %q, want 群昵称小明", msg.SenderName)
		}
		if conv.AuthorRole != "admin" {
			t.Fatalf("AuthorRole = %q, want admin", conv.AuthorRole)
		}
		if got := msg.PlainText(); got != "/help ping " {
			t.Fatalf("PlainText = %q, want %q", got, "/help ping ")
		}

		shortB, err := idmap.ResolveOrCreate(IDKindUser, "USR_OPEN_B")
		if err != nil {
			t.Fatal(err)
		}
		wantParts := []entity.ContentPart{
			{Type: entity.PartTypeText, Text: "/help ping "},
			{Type: entity.PartTypeAt, Text: "[@" + shortB + "]"},
			{Type: entity.PartTypeImage, URL: "https://cdn.qq.com/a.png", MIMEType: "image/png"},
			{Type: entity.PartTypeAudio, URL: "https://cdn.qq.com/a.silk", MIMEType: "audio/silk"},
			{Type: entity.PartTypeVideo, URL: "https://cdn.qq.com/v.mp4", MIMEType: "video/mp4"},
			{Type: entity.PartTypeFile, URL: "https://cdn.qq.com/doc.pdf", MIMEType: "application/pdf"},
		}
		if len(msg.Parts) != len(wantParts) {
			t.Fatalf("parts len = %d, want %d: %+v", len(msg.Parts), len(wantParts), msg.Parts)
		}
		for i, want := range wantParts {
			if msg.Parts[i] != want {
				t.Errorf("part[%d] = %+v, want %+v", i, msg.Parts[i], want)
			}
		}
	})

	t.Run("GROUP_MESSAGE_CREATE_双标识识别at_bot与不写入idmap", func(t *testing.T) {
		cases := []struct {
			name     string
			content  string
			mentions []wsMention
			wantAt   bool
		}{
			{name: "无at普通群消息", content: "大家好呀", wantAt: false},
			{name: "at_app_id", content: "<@" + appID + ">  你好", wantAt: true},
			{name: "at_READY_bot_user_id", content: "<@!" + botGatewayID + "> /status", wantAt: true},
			{
				name:     "at_alias_mapped_to_bot",
				content:  "<@!bot_alias> /ping",
				mentions: []wsMention{{ID: "bot_alias", UserOpenID: appID, Bot: true}},
				wantAt:   true,
			},
			{name: "at_everyone", content: "<@everyone> 开会", wantAt: false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				payload, _ := json.Marshal(map[string]any{
					"id":           "MSG_" + tc.name,
					"content":      tc.content,
					"group_openid": "GRP_OPEN_002",
					"mentions":     tc.mentions,
					"author": map[string]any{
						"member_openid": "USR_OPEN_C",
						"username":      "回落用户名",
					},
				})
				conv, ok, err := convertMessageEvent(DispatchEvent{
					Type:      EventGroupMessageCreate,
					Data:      payload,
					BotUserID: botGatewayID,
				}, idmap, appID)
				if err != nil || !ok {
					t.Fatalf("convert failed: ok=%v err=%v", ok, err)
				}
				if conv.Message.Mentioned != tc.wantAt {
					t.Fatalf("Mentioned = %v, want %v (parts=%+v)", conv.Message.Mentioned, tc.wantAt, conv.Message.Parts)
				}
				if conv.Message.SenderName != "回落用户名" {
					t.Fatalf("SenderName = %q, want 回落用户名", conv.Message.SenderName)
				}
				if tc.name == "at_READY_bot_user_id" && conv.Message.PlainText() != "/status" {
					t.Fatalf("剥离前置 @bot 后应得 /status, 实际 %q", conv.Message.PlainText())
				}
				if tc.name == "at_alias_mapped_to_bot" && conv.Message.PlainText() != "/ping" {
					t.Fatalf("剥离别名 @bot 后应得 /ping, 实际 %q", conv.Message.PlainText())
				}
				if tc.name == "at_everyone" && conv.Message.Render() != "[@全体] 开会" {
					t.Fatalf("Render = %q, want [@全体] 开会", conv.Message.Render())
				}
			})
		}

		// 确认机器人双标识及别名均未被误写入 idmap。
		for _, botID := range []string{appID, botGatewayID, "bot_alias"} {
			recs, err := idmap.LookupByOpenID(botID)
			if err != nil {
				t.Fatal(err)
			}
			if len(recs) != 0 {
				t.Fatalf("bot identity %q should not be persisted in idmap, got %+v", botID, recs)
			}
		}
	})

	t.Run("C2C_MESSAGE_CREATE_私聊转换与空ID合成和自回声过滤", func(t *testing.T) {
		raw := `{
			"id": "",
			"content": "私聊测试",
			"timestamp": "1732761600",
			"author": {
				"user_openid": "C2C_USR_001",
				"username": "私聊好友"
			}
		}`
		conv, ok, err := convertMessageEvent(DispatchEvent{
			Type:      EventC2CMessageCreate,
			Data:      json.RawMessage(raw),
			BotUserID: botGatewayID,
		}, idmap, appID)
		if err != nil || !ok {
			t.Fatalf("C2C convert failed: ok=%v err=%v", ok, err)
		}
		if conv.Message.MessageType != "private" || conv.Message.GroupID != "" || !conv.Message.Mentioned {
			t.Fatalf("unexpected C2C msg: %+v", conv.Message)
		}
		if conv.RawMsgID != "" || !strings.HasPrefix(conv.Message.MessageID, "qqbot:") {
			t.Fatalf("empty d.id should synthesize MessageID with empty RawMsgID, got msg=%q raw=%q", conv.Message.MessageID, conv.RawMsgID)
		}
		if conv.Message.Timestamp != 1732761600 {
			t.Fatalf("Timestamp = %d, want 1732761600", conv.Message.Timestamp)
		}

		// 自回声过滤：发送者命中 botGatewayID 时静默忽略。
		selfRaw := `{"id":"self1","content":"echo","group_openid":"G1","author":{"id":"` + botGatewayID + `"}}`
		_, ok, err = convertMessageEvent(DispatchEvent{
			Type:      EventGroupMessageCreate,
			Data:      json.RawMessage(selfRaw),
			BotUserID: botGatewayID,
		}, idmap, appID)
		if err != nil || ok {
			t.Fatalf("self echo should be skipped: ok=%v err=%v", ok, err)
		}
	})
}

func TestConvertNoticeEvents(t *testing.T) {
	idmap, err := OpenIDMap(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer idmap.Close()

	noticeTypes := []string{
		"GROUP_ADD_ROBOT",
		"GROUP_DEL_ROBOT",
		"FRIEND_ADD",
		"FRIEND_DEL",
		"C2C_MSG_REJECT",
		"C2C_MSG_RECEIVE",
		"GROUP_MSG_REJECT",
		"GROUP_MSG_RECEIVE",
	}
	ts := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC).Format(time.RFC3339)

	for _, nt := range noticeTypes {
		t.Run(nt, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]any{
				"group_openid":     "NOTICE_GRP",
				"op_member_openid": "NOTICE_USR",
				"timestamp":        ts,
			})
			evt, ok, err := convertNoticeEvent(DispatchEvent{
				Type: nt,
				Data: raw,
			}, idmap)
			if err != nil || !ok {
				t.Fatalf("convertNoticeEvent(%s) failed: ok=%v err=%v", nt, ok, err)
			}
			if evt.Type != entity.EventNotice || evt.SubType != nt {
				t.Fatalf("unexpected evt type/subType: %+v", evt)
			}
			if !strings.HasPrefix(evt.GroupID, "800") || !strings.HasPrefix(evt.UserID, "800") {
				t.Fatalf("notice IDs should be mapped to 800..., got group=%q user=%q", evt.GroupID, evt.UserID)
			}
		})
	}

	if _, ok, err := convertNoticeEvent(DispatchEvent{Type: "UNKNOWN_EVENT"}, idmap); err != nil || ok {
		t.Fatalf("unknown event should return ok=false, err=nil; got ok=%v err=%v", ok, err)
	}
}

func TestNormalizeAttachmentURLSecurityAndCases(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "uppercase_https", raw: "HTTPS://cdn.qq.com/a.png", want: "https://cdn.qq.com/a.png"},
		{name: "uppercase_http", raw: "HTTP://cdn.qq.com/a.png", want: "http://cdn.qq.com/a.png"},
		{name: "protocol_relative", raw: "//cdn.qq.com/a.png", want: "https://cdn.qq.com/a.png"},
		{name: "bare_domain_with_port", raw: "cdn.qq.com:8443/v.mp4", want: "https://cdn.qq.com:8443/v.mp4"},
		{name: "single_slash_abs_path", raw: "/etc/passwd", want: ""},
		{name: "single_slash_rel_media", raw: "/relative/a.png", want: ""},
		{name: "triple_slash", raw: "///evil", want: ""},
		{name: "backslash_path", raw: `\local\a.png`, want: ""},
		{name: "file_scheme", raw: "file:///etc/passwd", want: ""},
		{name: "ftp_scheme", raw: "ftp://cdn.qq.com/a.png", want: ""},
		{name: "windows_drive_path", raw: `C:\local\a.png`, want: ""},
		{name: "data_uri", raw: "data:image/png;base64,xxx", want: ""},
		{name: "javascript_uri", raw: "javascript:alert(1)", want: ""},
		{name: "empty", raw: "   ", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeAttachmentURL(tc.raw); got != tc.want {
				t.Fatalf("normalizeAttachmentURL(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}

	// 单斜杠路径在图片附件中必须降级为空 URL 占位，绝不透出触发本地 os.ReadFile。
	part, ok := convertAttachmentPart(wsAttachment{ContentType: "image/png", URL: "/etc/passwd"})
	if !ok {
		t.Fatal("image attachment with valid MIME should still produce placeholder part")
	}
	if part.Type != entity.PartTypeImage || part.URL != "" {
		t.Fatalf("unsafe URL must be stripped from image part, got %+v", part)
	}
	if _, ok := convertAttachmentPart(wsAttachment{ContentType: "", URL: "/etc/passwd"}); ok {
		t.Fatal("attachment with empty MIME and unsafe URL should be dropped")
	}
}

func TestConvertGroupFullMessageMentionAndSelfEcho(t *testing.T) {
	idmap, err := OpenIDMap(t.TempDir())
	if err != nil {
		t.Fatalf("OpenIDMap failed: %v", err)
	}
	defer idmap.Close()

	appID := "102030405"
	botGatewayID := "gw-bot-999"
	botUsername := "PlumeBot"
	boolPtr := func(v bool) *bool { return &v }

	t.Run("GROUP_MESSAGE_CREATE_is_you_与大小写与兜底识别", func(t *testing.T) {
		cases := []struct {
			name        string
			content     string
			mentions    []wsMention
			wantAt      bool
			wantPlain   string
			wantRender  string
			neverInMap  []string
			expectInMap []string
		}{
			{
				name:    "is_you_群成员维度openid对话",
				content: "<@BOT_GRP_OID> 你好呀",
				mentions: []wsMention{
					{ID: "BOT_MENTION_ID", MemberOpenID: "BOT_GRP_OID", Username: botUsername, Bot: true, IsYou: boolPtr(true)},
				},
				wantAt:     true,
				wantPlain:  "你好呀",
				wantRender: "你好呀",
				neverInMap: []string{"BOT_GRP_OID", "BOT_MENTION_ID"},
			},
			{
				name:    "is_you_群成员维度openid插件命令",
				content: "<@!BOT_GRP_OID> /help",
				mentions: []wsMention{
					{MemberOpenID: "BOT_GRP_OID", Username: "其他名字", Bot: true, IsYou: boolPtr(true)},
				},
				wantAt:     true,
				wantPlain:  "/help",
				wantRender: "/help",
				neverInMap: []string{"BOT_GRP_OID"},
			},
			{
				name:    "content与mentions大小写不一致",
				content: "<@bot_hex_oid> 看看这个",
				mentions: []wsMention{
					{MemberOpenID: "BOT_HEX_OID", Bot: true, IsYou: boolPtr(true)},
				},
				wantAt:     true,
				wantPlain:  "看看这个",
				wantRender: "看看这个",
				neverInMap: []string{"BOT_HEX_OID", "bot_hex_oid"},
			},
			{
				name:    "缺失is_you但bot为true且username匹配",
				content: "<@BOT_FALLBACK_OID> 晚安",
				mentions: []wsMention{
					{MemberOpenID: "BOT_FALLBACK_OID", Username: botUsername, Bot: true},
				},
				wantAt:     true,
				wantPlain:  "晚安",
				wantRender: "晚安",
				neverInMap: []string{"BOT_FALLBACK_OID"},
			},
			{
				name:    "显式is_you为false即使同名bot也不误判为自己",
				content: "<@OTHER_BOT_SAME_NAME> 你好",
				mentions: []wsMention{
					{MemberOpenID: "OTHER_BOT_SAME_NAME", Username: botUsername, Bot: true, IsYou: boolPtr(false)},
				},
				wantAt:      false,
				wantPlain:   " 你好",
				expectInMap: []string{"OTHER_BOT_SAME_NAME"},
			},
			{
				name:    "缺失is_you且bot为true但username不匹配",
				content: "<@OTHER_BOT_OID> 你好",
				mentions: []wsMention{
					{MemberOpenID: "OTHER_BOT_OID", Username: "OtherBot", Bot: true},
				},
				wantAt:      false,
				wantPlain:   " 你好",
				expectInMap: []string{"OTHER_BOT_OID"},
			},
			{
				name:    "scope为all的全体艾特",
				content: "<@ALL_TAG_ID> 通知",
				mentions: []wsMention{
					{ID: "ALL_TAG_ID", Scope: "all"},
				},
				wantAt:     false,
				wantPlain:  " 通知",
				wantRender: "[@全体] 通知",
				neverInMap: []string{"ALL_TAG_ID"},
			},
			{
				name:    "正文已剥离tag仅mentions带is_you时剥离前导空白",
				content: "  /ping",
				mentions: []wsMention{
					{MemberOpenID: "BOT_STRIPPED_OID", IsYou: boolPtr(true)},
				},
				wantAt:     true,
				wantPlain:  "/ping",
				wantRender: "/ping",
				neverInMap: []string{"BOT_STRIPPED_OID"},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				payload, _ := json.Marshal(map[string]any{
					"id":           "FULL_" + tc.name,
					"content":      tc.content,
					"group_openid": "GRP_FULL_001",
					"mentions":     tc.mentions,
					"author": map[string]any{
						"member_openid": "USR_FULL_A",
						"username":      "群友甲",
					},
				})
				conv, ok, err := convertMessageEvent(DispatchEvent{
					Type:        EventGroupMessageCreate,
					Data:        payload,
					BotUserID:   botGatewayID,
					BotUsername: botUsername,
				}, idmap, appID)
				if err != nil || !ok {
					t.Fatalf("convertMessageEvent failed: ok=%v err=%v", ok, err)
				}
				if conv.Message.Mentioned != tc.wantAt {
					t.Fatalf("Mentioned = %v, want %v (parts=%+v)", conv.Message.Mentioned, tc.wantAt, conv.Message.Parts)
				}
				if got := conv.Message.PlainText(); got != tc.wantPlain {
					t.Fatalf("PlainText = %q, want %q", got, tc.wantPlain)
				}
				if tc.wantRender != "" {
					if got := conv.Message.Render(); got != tc.wantRender {
						t.Fatalf("Render = %q, want %q", got, tc.wantRender)
					}
				}
				for _, oid := range tc.neverInMap {
					recs, err := idmap.LookupByOpenID(oid)
					if err != nil {
						t.Fatal(err)
					}
					if len(recs) != 0 {
						t.Fatalf("openid %q should not be persisted in idmap, got %+v", oid, recs)
					}
				}
				for _, oid := range tc.expectInMap {
					recs, err := idmap.LookupByOpenID(oid)
					if err != nil {
						t.Fatal(err)
					}
					if len(recs) != 1 || recs[0].Kind != IDKindUser {
						t.Fatalf("openid %q should be mapped as user, got %+v", oid, recs)
					}
				}
			})
		}
	})

	t.Run("GROUP_MESSAGE_CREATE_自回声过滤", func(t *testing.T) {
		echoCases := []struct {
			name   string
			author map[string]any
		}{
			{
				name: "author_is_you",
				author: map[string]any{
					"member_openid": "BOT_SELF_GRP_1",
					"is_you":        true,
				},
			},
			{
				name: "author_bot_username_match",
				author: map[string]any{
					"member_openid": "BOT_SELF_GRP_2",
					"username":      botUsername,
					"bot":           true,
				},
			},
		}
		for _, tc := range echoCases {
			t.Run(tc.name, func(t *testing.T) {
				payload, _ := json.Marshal(map[string]any{
					"id":           "ECHO_" + tc.name,
					"content":      "自回声测试",
					"group_openid": "GRP_FULL_001",
					"author":       tc.author,
				})
				_, ok, err := convertMessageEvent(DispatchEvent{
					Type:        EventGroupMessageCreate,
					Data:        payload,
					BotUserID:   botGatewayID,
					BotUsername: botUsername,
				}, idmap, appID)
				if err != nil || ok {
					t.Fatalf("self echo %s should be skipped: ok=%v err=%v", tc.name, ok, err)
				}
			})
		}
	})
}
