package qqbot

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/sqlite"
	"plumebot/internal/service/memory"
)

func TestQQBotGroupMemberReaderPaginationAndFailClosedRecall(t *testing.T) {
	ctx := context.Background()
	var reqURLs []string
	forbidden := false

	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"access_token":"tok-member-test","expires_in":7200}`)
	})
	mux.HandleFunc("/v2/groups/MEM_GRP_OPEN/members", func(w http.ResponseWriter, r *http.Request) {
		reqURLs = append(reqURLs, r.URL.String())
		if forbidden {
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"code":11253,"message":"member list permission denied"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		cursor := r.URL.Query().Get("cursor")
		if cursor == "" {
			_, _ = fmt.Fprint(w, `{
				"members": [
					{"member_openid": "OPEN_M1"},
					{"member_openid": "OPEN_M2"}
				],
				"next_cursor": "page-2"
			}`)
			return
		}
		_, _ = fmt.Fprint(w, `{
			"members": [
				{"member_openid": "OPEN_M2"},
				{"member_openid": "OPEN_M3"}
			],
			"next_cursor": ""
		}`)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	ts, err := NewTokenSource("mem-app", "mem-sec", TokenSourceOptions{
		TokenURL:   srv.URL + "/token",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	api, err := NewOpenAPIClient("mem-app", ts, OpenAPIOptions{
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
	defer idmap.Close()

	reader := newGroupMemberReader(api, idmap, "MEM_GRP_OPEN")
	members, err := reader.ListCurrentMembers(ctx)
	if err != nil {
		t.Fatalf("ListCurrentMembers failed: %v", err)
	}
	if len(members) != 3 {
		t.Fatalf("expected 3 deduplicated members, got %d: %v", len(members), members)
	}
	for _, m := range members {
		if !strings.HasPrefix(m, "800") || len(m) != 11 {
			t.Fatalf("member id should be 11-digit 800..., got %q", m)
		}
	}
	if len(reqURLs) != 2 || !strings.Contains(reqURLs[0], "limit=30") || !strings.Contains(reqURLs[1], "cursor=page-2") {
		t.Fatalf("unexpected pagination requests: %v", reqURLs)
	}

	// 验证 11253 无权限时返回 error，且上层 RecallService 自动 fail-closed 降级为仅检索本群历史并标 partial。
	forbidden = true
	if _, err := reader.ListCurrentMembers(ctx); err == nil || !strings.Contains(err.Error(), "11253") {
		t.Fatalf("expected 11253 error when forbidden, got %v", err)
	}

	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	grpShort, _ := idmap.ResolveOrCreate(IDKindGroup, "MEM_GRP_OPEN")
	uShort, _ := idmap.ResolveOrCreate(IDKindUser, "OPEN_M1")

	if err := store.SaveMessage(ctx, grpShort, entity.Message{
		MessageID:   "m-grp-1",
		GroupID:     grpShort,
		UserID:      uShort,
		MessageType: "group",
		Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "群里聊了火锅"}},
		Timestamp:   1700000001,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveMessage(ctx, "private:"+uShort, entity.Message{
		MessageID:   "m-priv-1",
		UserID:      uShort,
		MessageType: "private",
		Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "私聊也提了火锅"}},
		Timestamp:   1700000002,
	}); err != nil {
		t.Fatal(err)
	}

	recallSvc := memory.NewRecallService(store, nil, memory.RecallConfig{VectorEnabled: false})
	rCtx := domain.WithGroupMemberReader(ctx, reader)
	res, err := recallSvc.Recall(rCtx, entity.Session{GroupID: grpShort, UserID: uShort}, entity.RecallQuery{Text: "火锅"})
	if err != nil {
		t.Fatalf("Recall failed: %v", err)
	}
	if !res.Partial {
		t.Fatalf("expected Partial=true when GroupMemberReader fails with 11253")
	}
	for _, item := range res.Items {
		for _, msg := range item.Messages {
			if strings.Contains(msg.Text, "私聊") {
				t.Fatalf("fail-closed scope must NOT leak private messages when member reader fails: %+v", item)
			}
		}
	}
}
