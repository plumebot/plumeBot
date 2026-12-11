package onebot

import (
	"context"
	"strconv"
	"strings"
	"time"

	zero "github.com/wdvxdr1123/ZeroBot"

	"plumebot/internal/domain/entity"
)

const directorySyncTimeout = 5 * time.Second

// SyncGroupName 实时拉取 OneBot 群聊名称（禁用缓存）。
func (c *Client) SyncGroupName(ctx context.Context, groupID string) (string, error) {
	gid, err := parsePositiveOneBotID(groupID, "群 ID")
	if err != nil {
		return "", err
	}
	rsp, err := c.callDirectoryAction(ctx, "get_group_info", zero.Params{
		"group_id": gid,
		"no_cache": true,
	})
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(rsp.Data.Get("group_name").String())
	if name == "" {
		return "", entity.DirectorySyncErrorf("OneBot 未返回群 %s 的有效名称，请点击「更改」手动设置", strings.TrimSpace(groupID))
	}
	return name, nil
}

// SyncPrivateName 实时拉取 OneBot 私聊用户昵称（禁用缓存）。
func (c *Client) SyncPrivateName(ctx context.Context, userID string) (string, error) {
	uid, err := parsePositiveOneBotID(userID, "用户 ID")
	if err != nil {
		return "", err
	}
	rsp, err := c.callDirectoryAction(ctx, "get_stranger_info", zero.Params{
		"user_id":  uid,
		"no_cache": true,
	})
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(rsp.Data.Get("nickname").String())
	if name == "" {
		name = strings.TrimSpace(rsp.Data.Get("nick").String())
	}
	if name == "" {
		return "", entity.DirectorySyncErrorf("OneBot 未返回用户 %s 的有效昵称，请点击「更改」手动设置", strings.TrimSpace(userID))
	}
	return name, nil
}

// SyncMemberName 实时拉取 OneBot 群成员名片或昵称（禁用缓存）。
func (c *Client) SyncMemberName(ctx context.Context, groupID, userID string) (string, error) {
	gid, err := parsePositiveOneBotID(groupID, "群 ID")
	if err != nil {
		return "", err
	}
	uid, err := parsePositiveOneBotID(userID, "成员 ID")
	if err != nil {
		return "", err
	}
	rsp, err := c.callDirectoryAction(ctx, "get_group_member_info", zero.Params{
		"group_id": gid,
		"user_id":  uid,
		"no_cache": true,
	})
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(rsp.Data.Get("card").String())
	if name == "" {
		name = strings.TrimSpace(rsp.Data.Get("nickname").String())
	}
	if name == "" {
		return "", entity.DirectorySyncErrorf("OneBot 未返回群成员 %s/%s 的有效名称，请点击「更改」手动设置", strings.TrimSpace(groupID), strings.TrimSpace(userID))
	}
	return name, nil
}

func (c *Client) callDirectoryAction(ctx context.Context, action string, params zero.Params) (zero.APIResponse, error) {
	if c == nil {
		return zero.APIResponse{}, entity.DirectorySyncErrorf("OneBot 连接器未就绪")
	}
	callCtx, cancel := context.WithTimeout(ctx, directorySyncTimeout)
	defer cancel()

	var (
		rsp zero.APIResponse
		err error
	)
	if c.syncCallAction != nil {
		rsp, err = c.syncCallAction(callCtx, action, params)
	} else {
		bctx := c.botCtx()
		if bctx == nil {
			return zero.APIResponse{}, entity.DirectorySyncErrorf("OneBot 尚未连接，无法向平台同步名称")
		}
		rsp = bctx.CallActionWithContext(callCtx, action, params)
	}
	if err != nil {
		return zero.APIResponse{}, entity.DirectorySyncErrorf("调用 OneBot %s 失败: %v", action, err)
	}
	if rsp.Status != "ok" || rsp.RetCode != 0 {
		msg := strings.TrimSpace(rsp.Message)
		if msg == "" {
			msg = strings.TrimSpace(rsp.Wording)
		}
		if msg != "" {
			return zero.APIResponse{}, entity.DirectorySyncErrorf("OneBot %s 返回错误（retcode=%d）：%s", action, rsp.RetCode, msg)
		}
		return zero.APIResponse{}, entity.DirectorySyncErrorf("OneBot %s 返回错误（status=%s, retcode=%d）", action, rsp.Status, rsp.RetCode)
	}
	return rsp, nil
}

func parsePositiveOneBotID(raw, label string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	v, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || v <= 0 {
		return 0, entity.DirectorySyncErrorf("%s %q 不是有效的 OneBot 数字 ID，无法向平台同步", label, trimmed)
	}
	return v, nil
}
