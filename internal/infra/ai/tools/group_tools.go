package tools

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudwego/eino/components/tool"
	toolutils "github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
)

// GroupTools 提供群管理相关 Agent 工具，执行能力通过上下文中的 GroupManager 注入。
type GroupTools struct{}

func NewGroupTools() *GroupTools {
	return &GroupTools{}
}

type groupMuteArgs struct {
	UserID   string `json:"user_id" jsonschema:"required,description=目标群成员QQ号"`
	Duration int    `json:"duration" jsonschema:"required,description=禁言时长（秒），1~2592000（30 天上限）"`
}

type groupUnmuteArgs struct {
	UserID string `json:"user_id" jsonschema:"required,description=目标群成员QQ号"`
}

type groupKickArgs struct {
	UserID string `json:"user_id" jsonschema:"required,description=目标群成员QQ号"`
}

type groupSetCardArgs struct {
	UserID string `json:"user_id" jsonschema:"required,description=目标群成员QQ号"`
	Card   string `json:"card" jsonschema:"required,description=新的群名片内容"`
}

// GroupMute 返回禁言群成员工具。
func (g *GroupTools) GroupMute() tool.BaseTool {
	params, err := toolutils.GoStruct2ParamsOneOf[groupMuteArgs]()
	if err != nil {
		panic(err)
	}
	return toolutils.NewTool(&schema.ToolInfo{
		Name:        "group_mute",
		Desc:        "将某位群成员禁言指定时长。禁言属高危动作，仅当成员明显违规（刷屏、辱骂等）时调用；本群未显式关闭群管理开关且你和 bot 都是群主/管理员，任一不满足调用失败。仅群聊可用。",
		ParamsOneOf: params,
	}, g.groupMute)
}

// GroupUnmute 返回解除群成员禁言工具。
func (g *GroupTools) GroupUnmute() tool.BaseTool {
	params, err := toolutils.GoStruct2ParamsOneOf[groupUnmuteArgs]()
	if err != nil {
		panic(err)
	}
	return toolutils.NewTool(&schema.ToolInfo{
		Name:        "group_unmute",
		Desc:        "解除某位群成员的禁言。执行前校验本群未显式关闭群管理开关且你和 bot 都是群主/管理员，任一不满足调用失败。仅群聊可用。",
		ParamsOneOf: params,
	}, g.groupUnmute)
}

// GroupKick 返回移出群成员工具。
func (g *GroupTools) GroupKick() tool.BaseTool {
	params, err := toolutils.GoStruct2ParamsOneOf[groupKickArgs]()
	if err != nil {
		panic(err)
	}
	return toolutils.NewTool(&schema.ToolInfo{
		Name:        "group_kick",
		Desc:        "将某位群成员移出本群。踢人属最高危动作，仅当成员严重违规（广告、人身攻击）时调用；本群未显式关闭群管理开关且你和 bot 都是群主/管理员，任一不满足调用失败。仅群聊可用。",
		ParamsOneOf: params,
	}, g.groupKick)
}

// GroupSetCard 返回修改群名片工具。
func (g *GroupTools) GroupSetCard() tool.BaseTool {
	params, err := toolutils.GoStruct2ParamsOneOf[groupSetCardArgs]()
	if err != nil {
		panic(err)
	}
	return toolutils.NewTool(&schema.ToolInfo{
		Name:        "group_set_card",
		Desc:        "修改某位群成员的群名片。仅当用户明确要求改名片时调用；本群未显式关闭群管理开关且你和 bot 都是群主/管理员，任一不满足调用失败。仅群聊可用。",
		ParamsOneOf: params,
	}, g.groupSetCard)
}

func groupManagerFrom(ctx context.Context) (domain.GroupManager, error) {
	gm, ok := domain.GroupManagerFrom(ctx)
	if !ok {
		return nil, errors.New("缺少群管理执行能力（GroupManager 未注入）")
	}
	return gm, nil
}

func (g *GroupTools) groupMute(ctx context.Context, args groupMuteArgs) (string, error) {
	session, err := sessionFrom(ctx)
	if err != nil {
		return "", err
	}
	if session.GroupID == "" {
		return "", errors.New("仅群聊可执行群管理动作（当前会话无群 ID）")
	}
	gm, err := groupManagerFrom(ctx)
	if err != nil {
		return "", err
	}
	if err := gm.Execute(ctx, entity.GroupAction{Op: entity.GroupOpMute, Target: args.UserID, Duration: args.Duration}); err != nil {
		return "", fmt.Errorf("禁言失败: %w", err)
	}
	return fmt.Sprintf("已将 %s 禁言 %d 秒", args.UserID, args.Duration), nil
}

func (g *GroupTools) groupUnmute(ctx context.Context, args groupUnmuteArgs) (string, error) {
	session, err := sessionFrom(ctx)
	if err != nil {
		return "", err
	}
	if session.GroupID == "" {
		return "", errors.New("仅群聊可执行群管理动作（当前会话无群 ID）")
	}
	gm, err := groupManagerFrom(ctx)
	if err != nil {
		return "", err
	}
	if err := gm.Execute(ctx, entity.GroupAction{Op: entity.GroupOpUnmute, Target: args.UserID}); err != nil {
		return "", fmt.Errorf("解除禁言失败: %w", err)
	}
	return fmt.Sprintf("已解除 %s 的禁言", args.UserID), nil
}

func (g *GroupTools) groupKick(ctx context.Context, args groupKickArgs) (string, error) {
	session, err := sessionFrom(ctx)
	if err != nil {
		return "", err
	}
	if session.GroupID == "" {
		return "", errors.New("仅群聊可执行群管理动作（当前会话无群 ID）")
	}
	gm, err := groupManagerFrom(ctx)
	if err != nil {
		return "", err
	}
	if err := gm.Execute(ctx, entity.GroupAction{Op: entity.GroupOpKick, Target: args.UserID}); err != nil {
		return "", fmt.Errorf("踢人失败: %w", err)
	}
	return fmt.Sprintf("已将 %s 移出本群", args.UserID), nil
}

func (g *GroupTools) groupSetCard(ctx context.Context, args groupSetCardArgs) (string, error) {
	session, err := sessionFrom(ctx)
	if err != nil {
		return "", err
	}
	if session.GroupID == "" {
		return "", errors.New("仅群聊可执行群管理动作（当前会话无群 ID）")
	}
	gm, err := groupManagerFrom(ctx)
	if err != nil {
		return "", err
	}
	if err := gm.Execute(ctx, entity.GroupAction{Op: entity.GroupOpSetCard, Target: args.UserID, Card: args.Card}); err != nil {
		return "", fmt.Errorf("修改名片失败: %w", err)
	}
	return fmt.Sprintf("已将 %s 的名片改为「%s」", args.UserID, args.Card), nil
}
