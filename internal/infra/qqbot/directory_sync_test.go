package qqbot

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"plumebot/internal/domain/entity"
)

func newTestDirectorySyncClient(t *testing.T, h http.HandlerFunc) (*Client, string, string) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	ts, err := NewTokenSource("10001", "secret-123", TokenSourceOptions{
		TokenURL: srv.URL + "/token",
	})
	if err != nil {
		t.Fatalf("NewTokenSource 失败: %v", err)
	}
	api, err := NewOpenAPIClient("10001", ts, OpenAPIOptions{
		BaseURL: srv.URL,
	})
	if err != nil {
		t.Fatalf("NewOpenAPIClient 失败: %v", err)
	}
	idmap, err := OpenIDMap(t.TempDir())
	if err != nil {
		t.Fatalf("OpenIDMap 失败: %v", err)
	}
	t.Cleanup(func() { _ = idmap.Close() })

	groupShort, err := idmap.ResolveOrCreate(IDKindGroup, "GROUP_OPENID_ABC")
	if err != nil {
		t.Fatalf("ResolveOrCreate group 失败: %v", err)
	}
	userShort, err := idmap.ResolveOrCreate(IDKindUser, "USER_OPENID_XYZ")
	if err != nil {
		t.Fatalf("ResolveOrCreate user 失败: %v", err)
	}

	return &Client{
		appID: "10001",
		idmap: idmap,
		api:   api,
	}, groupShort, userShort
}

func TestQQBotDirectorySyncSuccessAndErrors(t *testing.T) {
	mode := "ok"
	client, groupShort, userShort := newTestDirectorySyncClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-1", "expires_in": 7200})
			return
		}
		switch mode {
		case "forbidden":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 11253, "message": "no permission"})
			return
		case "notfound":
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 40184001, "message": "unknown openid"})
			return
		case "empty":
			_ = json.NewEncoder(w).Encode(map[string]any{"group_name": "  ", "nickname": ""})
			return
		}

		switch r.URL.Path {
		case "/v2/groups/GROUP_OPENID_ABC/info":
			_ = json.NewEncoder(w).Encode(map[string]any{"group_openid": "GROUP_OPENID_ABC", "group_name": "官方测试群"})
		case "/v2/users/USER_OPENID_XYZ/info":
			_ = json.NewEncoder(w).Encode(map[string]any{"username": "官方用户小蓝"})
		case "/v2/groups/GROUP_OPENID_ABC/members/USER_OPENID_XYZ":
			_ = json.NewEncoder(w).Encode(map[string]any{"member_nickname": "群名片小蓝", "username": "官方用户小蓝"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	ctx := t.Context()

	// 1. 正常同步群、私聊、群成员。
	gName, err := client.SyncGroupName(ctx, groupShort)
	if err != nil || gName != "官方测试群" {
		t.Fatalf("SyncGroupName 失败: got=%q err=%v", gName, err)
	}
	pName, err := client.SyncPrivateName(ctx, userShort)
	if err != nil || pName != "官方用户小蓝" {
		t.Fatalf("SyncPrivateName 失败: got=%q err=%v", pName, err)
	}
	mName, err := client.SyncMemberName(ctx, groupShort, userShort)
	if err != nil || mName != "群名片小蓝" {
		t.Fatalf("SyncMemberName 失败: got=%q err=%v", mName, err)
	}

	// 2. 未映射 ID（如其他平台历史号）。
	if _, err := client.SyncGroupName(ctx, "123456"); !errors.Is(err, entity.ErrDirectorySyncFailed) {
		t.Fatalf("未映射群 ID 应返回 ErrDirectorySyncFailed, 实际: %v", err)
	}

	// 3. 11253 无权限错误提示。
	mode = "forbidden"
	if _, err := client.SyncGroupName(ctx, groupShort); !errors.Is(err, entity.ErrDirectorySyncFailed) || !strings.Contains(err.Error(), "白名单权限") {
		t.Fatalf("11253 应返回权限引导错误, 实际: %v", err)
	}

	// 4. 404 / 40184001 错误提示。
	mode = "notfound"
	if _, err := client.SyncPrivateName(ctx, userShort); !errors.Is(err, entity.ErrDirectorySyncFailed) || !strings.Contains(err.Error(), "手动设置名称") {
		t.Fatalf("404 应返回手动设置引导错误, 实际: %v", err)
	}

	// 5. 返回空名。
	mode = "empty"
	if _, err := client.SyncGroupName(ctx, groupShort); !errors.Is(err, entity.ErrDirectorySyncFailed) {
		t.Fatalf("空名称应返回 ErrDirectorySyncFailed, 实际: %v", err)
	}
}
