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
	// 最多拉 101 页（3030 条），超出 3000 人时触发上层截断标记。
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

type qqGroupMemberReader struct {
	api         *OpenAPIClient
	idmap       *IDMap
	groupOpenID string
}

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

// ListCurrentMembers 分页拉取当前群成员并映射为短号列表。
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
