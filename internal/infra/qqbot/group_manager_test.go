package qqbot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/sqlite"
)

func TestQQBotGroupManagerGuardsAndActions(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	idmap, err := OpenIDMap(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer idmap.Close()

	grpShort, _ := idmap.ResolveOrCreate(IDKindGroup, "GM_GRP_OPEN")
	adminShort, _ := idmap.ResolveOrCreate(IDKindUser, "GM_ADMIN_OPEN")
	memberShort, _ := idmap.ResolveOrCreate(IDKindUser, "GM_MEMBER_OPEN")
	targetShort, _ := idmap.ResolveOrCreate(IDKindUser, "GM_TARGET_OPEN")

	var mu sync.Mutex
	var calls []string
	var lastMuteBody qqMuteRequest
	var lastKickBody qqKickRequest
	roleRespCode := http.StatusOK
	roleRespBody := `{"member_openid":"GM_ADMIN_OPEN","role":"owner"}`
	actionRespCode := http.StatusOK
	actionRespBody := `{}`

	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"access_token":"tok-secret-value","expires_in":7200}`)
	})
	mux.HandleFunc("/v2/groups/GM_GRP_OPEN/members/GM_ADMIN_OPEN", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		code, body := roleRespCode, roleRespBody
		mu.Unlock()
		w.WriteHeader(code)
		_, _ = fmt.Fprint(w, body)
	})
	mux.HandleFunc("/v2/groups/GM_GRP_OPEN/members/GM_TARGET_OPEN/mute", func(w http.ResponseWriter, r *http.Request) {
		var req qqMuteRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		lastMuteBody = req
		code, body := actionRespCode, actionRespBody
		mu.Unlock()
		w.WriteHeader(code)
		_, _ = fmt.Fprint(w, body)
	})
	mux.HandleFunc("/v2/groups/GM_GRP_OPEN/members/GM_TARGET_OPEN", func(w http.ResponseWriter, r *http.Request) {
		var req qqKickRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		lastKickBody = req
		code, body := actionRespCode, actionRespBody
		mu.Unlock()
		w.WriteHeader(code)
		_, _ = fmt.Fprint(w, body)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	ts, err := NewTokenSource("gm-app", "gm-secret-value", TokenSourceOptions{
		TokenURL:   srv.URL + "/token",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	api, err := NewOpenAPIClient("gm-app", ts, OpenAPIOptions{
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("私聊与per_group开关关闭拒绝", func(t *testing.T) {
		privGM := newEventGroupManager(api, idmap, store, convertedMessage{
			Message: entity.Message{MessageType: "private", UserID: adminShort},
		})
		if err := privGM.Execute(ctx, entity.GroupAction{Op: entity.GroupOpMute, Target: targetShort, Duration: 60}); err == nil {
			t.Fatal("private message should reject group action")
		}

		if err := store.UpsertGroupConfig(ctx, entity.GroupConfig{GroupID: grpShort, GroupMgmtEnabled: 0}); err != nil {
			t.Fatal(err)
		}
		gm := newEventGroupManager(api, idmap, store, convertedMessage{
			Message:      entity.Message{MessageType: "group", GroupID: grpShort, UserID: adminShort},
			GroupOpenID:  "GM_GRP_OPEN",
			AuthorOpenID: "GM_ADMIN_OPEN",
			AuthorRole:   "admin",
		})
		err := gm.Execute(ctx, entity.GroupAction{Op: entity.GroupOpMute, Target: targetShort, Duration: 60})
		if err == nil || !strings.Contains(err.Error(), "group_mgmt_enabled=0") {
			t.Fatalf("expected group_mgmt_enabled=0 error, got %v", err)
		}
		// 恢复为开启。
		if err := store.UpsertGroupConfig(ctx, entity.GroupConfig{GroupID: grpShort, GroupMgmtEnabled: 1}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("角色护栏与set_card拒绝与mute钳制和kick执行", func(t *testing.T) {
		memberGM := newEventGroupManager(api, idmap, store, convertedMessage{
			Message:      entity.Message{MessageType: "group", GroupID: grpShort, UserID: memberShort},
			GroupOpenID:  "GM_GRP_OPEN",
			AuthorOpenID: "GM_MEMBER_OPEN",
			AuthorRole:   "member",
		})
		if err := memberGM.Execute(ctx, entity.GroupAction{Op: entity.GroupOpMute, Target: targetShort, Duration: 60}); err == nil || !strings.Contains(err.Error(), "仅群主/管理员") {
			t.Fatalf("member should be rejected, got %v", err)
		}

		adminGM := newEventGroupManager(api, idmap, store, convertedMessage{
			Message:      entity.Message{MessageType: "group", GroupID: grpShort, UserID: adminShort},
			GroupOpenID:  "GM_GRP_OPEN",
			AuthorOpenID: "GM_ADMIN_OPEN",
			AuthorRole:   "admin",
		})

		if err := adminGM.Execute(ctx, entity.GroupAction{Op: entity.GroupOpSetCard, Target: targetShort, Card: "新名片"}); err == nil || !strings.Contains(err.Error(), "不支持修改成员群名片") {
			t.Fatalf("set_card should return clear unsupported error, got %v", err)
		}

		if err := adminGM.Execute(ctx, entity.GroupAction{Op: entity.GroupOpMute, Target: targetShort, Duration: maxMuteDurationSeconds + 123}); err != nil {
			t.Fatalf("mute failed: %v", err)
		}
		mu.Lock()
		if lastMuteBody.MuteSeconds != "2592000" {
			mu.Unlock()
			t.Fatalf("expected clamped mute_seconds 2592000, got %q", lastMuteBody.MuteSeconds)
		}
		mu.Unlock()

		if err := adminGM.Execute(ctx, entity.GroupAction{Op: entity.GroupOpUnmute, Target: targetShort}); err != nil {
			t.Fatalf("unmute failed: %v", err)
		}
		mu.Lock()
		if lastMuteBody.MuteSeconds != "0" {
			mu.Unlock()
			t.Fatalf("expected unmute mute_seconds 0, got %q", lastMuteBody.MuteSeconds)
		}
		mu.Unlock()

		if err := adminGM.Execute(ctx, entity.GroupAction{Op: entity.GroupOpKick, Target: targetShort}); err != nil {
			t.Fatalf("kick failed: %v", err)
		}
		mu.Lock()
		if lastKickBody.AddBlacklist || lastKickBody.DeleteHistoryMsgDays != 0 {
			mu.Unlock()
			t.Fatalf("unexpected kick body: %+v", lastKickBody)
		}
		mu.Unlock()
	})

	t.Run("缺失入站角色时回源查询单成员及11253无权限降级且不泄露凭证", func(t *testing.T) {
		noRoleGM := newEventGroupManager(api, idmap, store, convertedMessage{
			Message:      entity.Message{MessageType: "group", GroupID: grpShort, UserID: adminShort},
			GroupOpenID:  "GM_GRP_OPEN",
			AuthorOpenID: "GM_ADMIN_OPEN",
			AuthorRole:   "",
		})

		// 回源返回 owner → 通过并执行禁言，但执行遇到 11253。
		mu.Lock()
		roleRespCode = http.StatusOK
		roleRespBody = `{"member_openid":"GM_ADMIN_OPEN","role":"owner"}`
		actionRespCode = http.StatusForbidden
		actionRespBody = `{"code":11253,"message":"no permission"}`
		mu.Unlock()

		err := noRoleGM.Execute(ctx, entity.GroupAction{Op: entity.GroupOpMute, Target: targetShort, Duration: 60})
		if err == nil || !strings.Contains(err.Error(), "11253") || !strings.Contains(err.Error(), "白名单") {
			t.Fatalf("expected 11253 friendly error, got %v", err)
		}
		if strings.Contains(err.Error(), "tok-secret-value") || strings.Contains(err.Error(), "gm-secret-value") {
			t.Fatalf("error leaked credentials: %v", err)
		}

		// 回源查角色接口本身返回 11253 → fail-closed 拒绝。
		mu.Lock()
		roleRespCode = http.StatusForbidden
		roleRespBody = `{"code":11253,"message":"no member query permission"}`
		mu.Unlock()
		err = noRoleGM.Execute(ctx, entity.GroupAction{Op: entity.GroupOpMute, Target: targetShort, Duration: 60})
		if err == nil || !strings.Contains(err.Error(), "11253") {
			t.Fatalf("expected role query fail-closed error, got %v", err)
		}
	})
}
