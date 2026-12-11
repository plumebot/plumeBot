package qqbot

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"plumebot/internal/domain/entity"
)

const (
	directorySyncTimeout = 5 * time.Second
	errCodeUnknownOpenID = 40184001
)

type qqGroupInfoResp struct {
	GroupName string `json:"group_name"`
	Name      string `json:"name"`
}

type qqUserInfoResp struct {
	Nickname string `json:"nickname"`
	Username string `json:"username"`
	Nick     string `json:"nick"`
}

type qqGroupMemberDetailResp struct {
	MemberNickname string `json:"member_nickname"`
	Nickname       string `json:"nickname"`
	Username       string `json:"username"`
	Nick           string `json:"nick"`
}

// SyncGroupName 经由映射短号反查 group_openid 并请求 QQ 官方接口获取当前群名称。
func (c *Client) SyncGroupName(ctx context.Context, groupID string) (string, error) {
	if c == nil || c.api == nil || c.idmap == nil {
		return "", entity.DirectorySyncErrorf("QQBot 连接器未就绪")
	}
	gid := strings.TrimSpace(groupID)
	kind, openID, ok := c.idmap.LookupOpenID(gid)
	if !ok || kind != IDKindGroup || strings.TrimSpace(openID) == "" {
		return "", entity.DirectorySyncErrorf("群 %s 无 QQ 官方机器人映射记录（可能为其他平台历史群号），请点击「更改」手动设置名称", gid)
	}

	callCtx, cancel := context.WithTimeout(ctx, directorySyncTimeout)
	defer cancel()

	var resp qqGroupInfoResp
	path := "/v2/groups/" + url.PathEscape(openID) + "/info"
	if err := c.api.Get(callCtx, path, &resp); err != nil {
		return "", formatDirectorySyncAPIError("群名称", err)
	}
	name := firstNonEmpty(resp.GroupName, resp.Name)
	if name == "" {
		return "", entity.DirectorySyncErrorf("QQ 官方平台未返回有效群名称，请点击「更改」手动设置")
	}
	return name, nil
}

// SyncPrivateName 经由映射短号反查 user_openid 并请求 QQ 官方接口获取用户当前昵称。
func (c *Client) SyncPrivateName(ctx context.Context, userID string) (string, error) {
	if c == nil || c.api == nil || c.idmap == nil {
		return "", entity.DirectorySyncErrorf("QQBot 连接器未就绪")
	}
	uid := strings.TrimSpace(userID)
	kind, openID, ok := c.idmap.LookupOpenID(uid)
	if !ok || kind != IDKindUser || strings.TrimSpace(openID) == "" {
		return "", entity.DirectorySyncErrorf("用户 %s 无 QQ 官方机器人映射记录（可能为其他平台历史账号），请点击「更改」手动设置名称", uid)
	}

	callCtx, cancel := context.WithTimeout(ctx, directorySyncTimeout)
	defer cancel()

	var resp qqUserInfoResp
	path := "/v2/users/" + url.PathEscape(openID) + "/info"
	if err := c.api.Get(callCtx, path, &resp); err != nil {
		return "", formatDirectorySyncAPIError("用户昵称", err)
	}
	name := firstNonEmpty(resp.Nickname, resp.Username, resp.Nick)
	if name == "" {
		return "", entity.DirectorySyncErrorf("QQ 官方平台未返回有效用户昵称，请点击「更改」手动设置")
	}
	return name, nil
}

// SyncMemberName 经由映射短号反查 group_openid 与 member_openid 并请求 QQ 官方接口获取群成员当前昵称。
func (c *Client) SyncMemberName(ctx context.Context, groupID, userID string) (string, error) {
	if c == nil || c.api == nil || c.idmap == nil {
		return "", entity.DirectorySyncErrorf("QQBot 连接器未就绪")
	}
	gid := strings.TrimSpace(groupID)
	uid := strings.TrimSpace(userID)
	gKind, groupOpenID, gOK := c.idmap.LookupOpenID(gid)
	if !gOK || gKind != IDKindGroup || strings.TrimSpace(groupOpenID) == "" {
		return "", entity.DirectorySyncErrorf("群 %s 无 QQ 官方机器人映射记录，请点击「更改」手动设置名称", gid)
	}
	uKind, memberOpenID, uOK := c.idmap.LookupOpenID(uid)
	if !uOK || uKind != IDKindUser || strings.TrimSpace(memberOpenID) == "" {
		return "", entity.DirectorySyncErrorf("群成员 %s 无 QQ 官方机器人映射记录，请点击「更改」手动设置名称", uid)
	}

	callCtx, cancel := context.WithTimeout(ctx, directorySyncTimeout)
	defer cancel()

	var resp qqGroupMemberDetailResp
	path := "/v2/groups/" + url.PathEscape(groupOpenID) + "/members/" + url.PathEscape(memberOpenID)
	if err := c.api.Get(callCtx, path, &resp); err != nil {
		return "", formatDirectorySyncAPIError("群成员昵称", err)
	}
	name := firstNonEmpty(resp.MemberNickname, resp.Nickname, resp.Username, resp.Nick)
	if name == "" {
		return "", entity.DirectorySyncErrorf("QQ 官方平台未返回有效群成员昵称，请点击「更改」手动设置")
	}
	return name, nil
}

func formatDirectorySyncAPIError(label string, err error) error {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		if apiErr.Code == errCodeNoPermission || apiErr.StatusCode == 403 {
			return entity.DirectorySyncErrorf("获取%s被 QQ 官方平台拒绝（code=%d, status=%d，应用未开通该接口白名单权限），请点击「更改」手动设置名称",
				label, apiErr.Code, apiErr.StatusCode)
		}
		if apiErr.StatusCode == 404 || apiErr.Code == errCodeUnknownOpenID {
			return entity.DirectorySyncErrorf("QQ 官方平台未返回该%s（code=%d, status=%d），请点击「更改」手动设置名称",
				label, apiErr.Code, apiErr.StatusCode)
		}
		return entity.DirectorySyncErrorf("获取%s失败（code=%d, status=%d）：%s",
			label, apiErr.Code, apiErr.StatusCode, apiErr.Message)
	}
	return entity.DirectorySyncErrorf("获取%s失败: %v", label, err)
}
