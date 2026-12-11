package onebot

import (
	"context"
	"errors"
	"testing"

	"github.com/tidwall/gjson"
	zero "github.com/wdvxdr1123/ZeroBot"

	"plumebot/internal/domain/entity"
)

func TestOneBotDirectorySync(t *testing.T) {
	var lastAction string
	var lastParams zero.Params
	var nextResp zero.APIResponse
	var nextErr error

	c := &Client{
		syncCallAction: func(_ context.Context, action string, params zero.Params) (zero.APIResponse, error) {
			lastAction = action
			lastParams = params
			return nextResp, nextErr
		},
	}

	// 1. 群名称同步（必须带 no_cache: true）。
	nextResp = zero.APIResponse{
		Status: "ok",
		Data:   gjson.Parse(`{"group_name":"新群名称"}`),
	}
	got, err := c.SyncGroupName(context.Background(), "123456")
	if err != nil {
		t.Fatalf("SyncGroupName 失败: %v", err)
	}
	if got != "新群名称" || lastAction != "get_group_info" || lastParams["group_id"] != int64(123456) || lastParams["no_cache"] != true {
		t.Fatalf("SyncGroupName 参数或返回值不符: got=%q action=%q params=%+v", got, lastAction, lastParams)
	}

	// 2. 私聊昵称同步（nickname 优先，空时回落 nick）。
	nextResp = zero.APIResponse{Status: "ok", Data: gjson.Parse(`{"nick":"备用昵称"}`)}
	got, err = c.SyncPrivateName(context.Background(), "654321")
	if err != nil || got != "备用昵称" || lastAction != "get_stranger_info" || lastParams["no_cache"] != true {
		t.Fatalf("SyncPrivateName 回落失败: got=%q err=%v action=%q params=%+v", got, err, lastAction, lastParams)
	}

	// 3. 群成员名称同步（card 优先，空时回落 nickname）。
	nextResp = zero.APIResponse{Status: "ok", Data: gjson.Parse(`{"card":"群名片甲","nickname":"QQ昵称"}`)}
	got, err = c.SyncMemberName(context.Background(), "123456", "654321")
	if err != nil || got != "群名片甲" || lastAction != "get_group_member_info" || lastParams["no_cache"] != true {
		t.Fatalf("SyncMemberName 失败: got=%q err=%v action=%q params=%+v", got, err, lastAction, lastParams)
	}

	// 4. 非数字 ID 与失败响应统一返回 ErrDirectorySyncFailed。
	if _, err := c.SyncGroupName(context.Background(), "bad-id"); !errors.Is(err, entity.ErrDirectorySyncFailed) {
		t.Fatalf("非法 ID 应返回 ErrDirectorySyncFailed, 实际: %v", err)
	}
	nextResp = zero.APIResponse{Status: "failed", RetCode: 100, Message: "group not found"}
	if _, err := c.SyncGroupName(context.Background(), "123456"); !errors.Is(err, entity.ErrDirectorySyncFailed) {
		t.Fatalf("平台错误应返回 ErrDirectorySyncFailed, 实际: %v", err)
	}
	nextResp = zero.APIResponse{Status: "ok", Data: gjson.Parse(`{"group_name":"   "}`)}
	if _, err := c.SyncGroupName(context.Background(), "123456"); !errors.Is(err, entity.ErrDirectorySyncFailed) {
		t.Fatalf("空群名应返回 ErrDirectorySyncFailed, 实际: %v", err)
	}

	// 5. 未连接客户端返回友好错误。
	if _, err := (&Client{}).SyncGroupName(context.Background(), "123456"); !errors.Is(err, entity.ErrDirectorySyncFailed) {
		t.Fatalf("未连接时应返回 ErrDirectorySyncFailed, 实际: %v", err)
	}
}
