package qqbot

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"plumebot/internal/domain"
)

const (
	groupMemberListTimeout = 3 * time.Second
	groupMemberPageLimit   = 30
	// 取 101 页（最多 3030 条），使 >3000 人的超大群能触发上层 RecallService 的 >3000 截断 partial 标记。
	maxGroupMemberPages = 101
)

type groupMembersResponse struct {
	Members    []groupMemberItem `json:"members"`
	NextCursor string            `json:"next_cursor"`
	Cursor     string            `json:"cursor"`
}

type groupMemberItem struct {
	MemberOpenID string `json:"member_openid"`
	OpenID       string `json:"openid"`
	UserOpenID   string `json:"user_openid"`
	ID           string `json:"id"`
}

// qqGroupMemberReader 实现 domain.GroupMemberReader，按 cursor 分页读取 QQ 官方群成员并映射为 800... 短号。
// 整体超时 3s，高阶权限不足（如 code=11253）或接口异常时直接返回 error，交由上层 RecallService fail-closed 降级。
type qqGroupMemberReader struct {
	api         *OpenAPIClient
	idmap       *IDMap
	groupOpenID string
}

var _ domain.GroupMemberReader = (*qqGroupMemberReader)(nil)

func newGroupMemberReader(api *OpenAPIClient, idmap *IDMap, groupOpenID string) domain.GroupMemberReader {
	if api == nil || idmap == nil || strings.TrimSpace(groupOpenID) == "" {
		return nil
	}
	return &qqGroupMemberReader{
		api:         api,
		idmap:       idmap,
		groupOpenID: strings.TrimSpace(groupOpenID),
	}
}

// ListCurrentMembers 分页拉取当前群成员并映射为去重后的 11 位数字短号列表。
func (r *qqGroupMemberReader) ListCurrentMembers(ctx context.Context) ([]string, error) {
	if r == nil || r.api == nil || r.idmap == nil || r.groupOpenID == "" {
		return nil, errors.New("当前事件不是有效群聊")
	}

	callCtx, cancel := context.WithTimeout(ctx, groupMemberListTimeout)
	defer cancel()

	var members []string
	seen := make(map[string]struct{})
	seenCursors := make(map[string]struct{})
	cursor := ""

	basePath := "/v2/groups/" + url.PathEscape(r.groupOpenID) + "/members?limit=" + strconv.Itoa(groupMemberPageLimit)

	for page := 0; page < maxGroupMemberPages; page++ {
		path := basePath
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}

		var resp groupMembersResponse
		if err := r.api.Get(callCtx, path, &resp); err != nil {
			return nil, formatGroupAPIError("获取 QQBot 群成员列表", err)
		}

		for _, item := range resp.Members {
			openID := firstNonEmpty(item.MemberOpenID, item.OpenID, item.UserOpenID, item.ID)
			if openID == "" {
				return nil, errors.New("QQBot 群成员列表包含无效成员 openid")
			}
			shortID, err := r.idmap.ResolveOrCreate(IDKindUser, openID)
			if err != nil {
				return nil, fmt.Errorf("映射 QQBot 群成员失败: %w", err)
			}
			if _, ok := seen[shortID]; ok {
				continue
			}
			seen[shortID] = struct{}{}
			members = append(members, shortID)
		}

		nextCursor := strings.TrimSpace(firstNonEmpty(resp.NextCursor, resp.Cursor))
		if nextCursor == "" || len(resp.Members) == 0 {
			break
		}
		if _, visited := seenCursors[nextCursor]; visited {
			break
		}
		seenCursors[nextCursor] = struct{}{}
		cursor = nextCursor
	}

	if len(members) == 0 {
		return nil, errors.New("QQBot 群成员列表为空")
	}
	return members, nil
}
