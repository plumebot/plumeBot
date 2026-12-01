package tools

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudwego/eino/components/tool"
	toolutils "github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
	"go.uber.org/zap"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

// MemoryTools 提供成员事实与群黑话写入工具。
type MemoryTools struct {
	store domain.Storage
}

func NewMemoryTools(store domain.Storage) *MemoryTools {
	return &MemoryTools{store: store}
}

type storeFactArgs struct {
	UserID string `json:"user_id" jsonschema:"description=目标用户QQ号；缺省为当前说话人"`
	Fact   string `json:"fact" jsonschema:"required,description=要记住的事实，一句完整的陈述"`
}

type learnJargonArgs struct {
	Jargon string `json:"jargon" jsonschema:"required,description=新学到的群黑话/梗"`
}

type forgetFactArgs struct {
	UserID string `json:"user_id" jsonschema:"description=目标用户QQ号；缺省为当前说话人"`
	Fact   string `json:"fact" jsonschema:"required,description=要删除的事实，与存储时保持一致"`
}

// StoreFact 返回记录成员事实工具。
func (m *MemoryTools) StoreFact() tool.BaseTool {
	params, err := toolutils.GoStruct2ParamsOneOf[storeFactArgs]()
	if err != nil {
		panic(err)
	}
	return toolutils.NewTool(&schema.ToolInfo{
		Name:        "store_fact",
		Desc:        "记住一条关于某位群成员的长期事实（如爱好、习惯、个人信息），写入该成员的个人记忆。重复的相同事实会被自动去重；若已有旧事实需要更正，请先用 forget_fact 删除旧事实再调用本工具。",
		ParamsOneOf: params,
	}, m.storeFact)
}

// LearnJargon 返回学习群黑话工具。
func (m *MemoryTools) LearnJargon() tool.BaseTool {
	params, err := toolutils.GoStruct2ParamsOneOf[learnJargonArgs]()
	if err != nil {
		panic(err)
	}
	return toolutils.NewTool(&schema.ToolInfo{
		Name:        "learn_jargon",
		Desc:        "学习一条群聊特有的黑话、梗或专用称呼，写入群黑话词典（状态为待确认，经人工审核后生效）。仅在群聊中调用。",
		ParamsOneOf: params,
	}, m.learnJargon)
}

// ForgetFact 返回删除成员事实工具。
func (m *MemoryTools) ForgetFact() tool.BaseTool {
	params, err := toolutils.GoStruct2ParamsOneOf[forgetFactArgs]()
	if err != nil {
		panic(err)
	}
	return toolutils.NewTool(&schema.ToolInfo{
		Name:        "forget_fact",
		Desc:        "删除一条之前记住的关于某群成员的事实（事实过期、被更正或不再适用时调用）。",
		ParamsOneOf: params,
	}, m.forgetFact)
}

func sessionFrom(ctx context.Context) (entity.Session, error) {
	session, ok := entity.SessionFrom(ctx)
	if !ok {
		return entity.Session{}, errors.New("缺少会话上下文（group_id/user_id），无法写入记忆")
	}
	return session, nil
}

func (m *MemoryTools) storeFact(ctx context.Context, args storeFactArgs) (string, error) {
	session, err := sessionFrom(ctx)
	if err != nil {
		return "", err
	}
	uid := args.UserID
	if uid == "" {
		uid = session.UserID
	}
	if err := m.store.AddMemberFact(ctx, session.GroupID, uid, args.Fact); err != nil {
		logMemoryWrite(ctx, "store_fact", session, uid, args.Fact, err)
		return "", fmt.Errorf("写入事实失败: %w", err)
	}
	logMemoryWrite(ctx, "store_fact", session, uid, args.Fact, nil)
	return fmt.Sprintf("已记住：%s 的事实「%s」", uid, args.Fact), nil
}

func (m *MemoryTools) learnJargon(ctx context.Context, args learnJargonArgs) (string, error) {
	session, err := sessionFrom(ctx)
	if err != nil {
		return "", err
	}
	if session.GroupID == "" {
		return "", errors.New("仅群聊可学习黑话（当前会话无群 ID）")
	}
	if err := m.store.AddJargon(ctx, session.GroupID, args.Jargon); err != nil {
		logMemoryWrite(ctx, "learn_jargon", session, "", args.Jargon, err)
		return "", fmt.Errorf("学习黑话失败: %w", err)
	}
	logMemoryWrite(ctx, "learn_jargon", session, "", args.Jargon, nil)
	return fmt.Sprintf("已学习黑话「%s」，状态：待确认", args.Jargon), nil
}

func (m *MemoryTools) forgetFact(ctx context.Context, args forgetFactArgs) (string, error) {
	session, err := sessionFrom(ctx)
	if err != nil {
		return "", err
	}
	uid := args.UserID
	if uid == "" {
		uid = session.UserID
	}
	if err := m.store.DeleteMemberFact(ctx, session.GroupID, uid, args.Fact); err != nil {
		logMemoryWrite(ctx, "forget_fact", session, uid, args.Fact, err)
		return "", fmt.Errorf("删除事实失败: %w", err)
	}
	logMemoryWrite(ctx, "forget_fact", session, uid, args.Fact, nil)
	return fmt.Sprintf("已删除事实「%s」", args.Fact), nil
}

func logMemoryWrite(ctx context.Context, kind string, session entity.Session, uid, target string, err error) {
	l := logger.From(ctx)
	fields := []zap.Field{
		logger.S("tool", kind),
		logger.S("group_id", session.GroupID),
		logger.S("user_id", session.UserID),
	}
	if uid != "" {
		fields = append(fields, logger.S("target_user", uid))
	}
	if target != "" {
		fields = append(fields, logger.S("content", target))
	}
	if err != nil {
		fields = append(fields, logger.Err(err))
		l.Warn("记忆写入失败", fields...)
		return
	}
	l.Info("记忆写入", fields...)
}
