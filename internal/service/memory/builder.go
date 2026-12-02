package memory

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
)

const replyInstruction = "请根据以下对话内容和自身人设，自然回复最后一条消息。"

// BuildMessages 组装包含人设、会话画像、历史摘要、窗口消息与当前消息的对话上下文。
func (s *MemoryService) BuildMessages(ctx context.Context, msg entity.Message, botID string) ([]entity.ChatMessage, error) {
	sessionID := msg.SessionKey()
	win, err := s.memory.GetWindow(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("读取窗口失败: %w", err)
	}
	rt := s.runtimeSnapshot()

	cur := msg
	s.describeCandidates(ctx, rt, win, &cur)

	out := make([]entity.ChatMessage, 0, len(win)+2)
	out = append(out, entity.ChatMessage{
		Role:  entity.RoleSystem,
		Parts: []entity.ContentPart{{Type: entity.PartTypeText, Text: s.buildSystemText(ctx, rt, msg, win, botID)}},
	})
	for i, m := range win {
		if msg.MessageID != "" && m.MessageID == msg.MessageID {
			continue
		}
		// 空 MessageID 时仅对窗口末尾按发送者和时间戳去重
		if msg.MessageID == "" && i == len(win)-1 && m.UserID == msg.UserID && m.Timestamp == msg.Timestamp {
			continue
		}
		out = append(out, toChatMessage(m, botID))
	}
	out = append(out, entity.ChatMessage{
		Role:  entity.RoleUser,
		Parts: []entity.ContentPart{{Type: entity.PartTypeText, Text: speakerText(cur)}},
	})
	return out, nil
}

func (s *MemoryService) describeCandidates(ctx context.Context, rt builderRuntime, win []entity.Message, cur *entity.Message) {
	if rt.describer == nil {
		return
	}
	rounds := rt.describeRecentRounds()
	capPerMsg := rt.describePerTurnCap()

	start := len(win) - rounds
	if start < 0 {
		start = 0
	}
	covered := false
	for i := start; i < len(win); i++ {
		s.describeMessage(ctx, rt.describer, &win[i], capPerMsg)
		if sameMessage(win[i], *cur) {
			// 当前消息已在窗口副本中描述，同步到 cur
			cur.Parts = win[i].Parts
			covered = true
		}
	}
	if !covered {
		s.describeMessage(ctx, rt.describer, cur, capPerMsg)
	}
}

func (s *MemoryService) describeMessage(ctx context.Context, describer domain.MediaDescriber, m *entity.Message, limit int) {
	described := 0
	for j := range m.Parts {
		if m.Parts[j].Type != entity.PartTypeImage || m.Parts[j].Description != "" {
			continue
		}
		if described >= limit {
			break
		}
		desc, err := describer.Describe(ctx, m.Parts[j])
		if err != nil {
			logger.Warn("图片描述失败，回退 [图片]",
				logger.S("message_id", m.MessageID),
				logger.S("url", m.Parts[j].URL),
				logger.S("file_hash", hashPrefix(m.Parts[j].FileHash)),
				logger.Err(err))
			continue
		}
		m.Parts[j].Description = desc
		described++
		logger.Debug("图片描述成功",
			logger.S("message_id", m.MessageID),
			logger.S("file_hash", hashPrefix(m.Parts[j].FileHash)),
			logger.I("desc_chars", len(desc)))
		if m.MessageID == "" {
			// 空 MessageID 无可靠落库目标，不持久化也不回填窗口
			continue
		}
		if err := s.store.UpdateMessageParts(ctx, m.MessageID, m.Parts); err != nil {
			logger.Warn("持久化图片描述失败", logger.S("message_id", m.MessageID), logger.Err(err))
		} else {
			s.notifyRecallSourceChanged()
		}
		s.backfillParts(ctx, m.SessionKey(), m.MessageID, m.Parts)
	}
}

type backfillWindow interface {
	BackfillParts(ctx context.Context, sessionID, messageID string, parts []entity.ContentPart)
}

func (s *MemoryService) backfillParts(ctx context.Context, sessionID, messageID string, parts []entity.ContentPart) {
	if bw, ok := s.memory.(backfillWindow); ok {
		bw.BackfillParts(ctx, sessionID, messageID, parts)
	}
}

func hashPrefix(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func sameMessage(m, cur entity.Message) bool {
	if cur.MessageID != "" {
		return m.MessageID == cur.MessageID
	}
	return m.UserID == cur.UserID && m.Timestamp == cur.Timestamp
}

func (s *MemoryService) buildSystemText(ctx context.Context, rt builderRuntime, msg entity.Message, win []entity.Message, botID string) string {
	blocks := []string{
		s.personaText(ctx, rt),
		s.buildProfileText(ctx, rt, msg, win, botID),
		s.buildSummaryText(ctx, msg.SessionKey()),
	}
	return strings.Join(blocks, "\n\n") + "\n\n" + replyInstruction
}

func (s *MemoryService) personaText(ctx context.Context, rt builderRuntime) string {
	name := rt.agentName
	if name == "" {
		name = config.DefaultAgentName
	}
	p, err := s.store.GetPersonaByAgent(ctx, name)
	if err == nil && p != nil && strings.TrimSpace(p.SystemPrompt) != "" {
		return p.SystemPrompt
	}
	if err != nil && !errors.Is(err, entity.ErrNotFound) {
		logger.Warn("加载人格模板失败，使用兜底人设", logger.S("agent", name), logger.Err(err))
	}
	if rt.defaultPersona != "" {
		return rt.defaultPersona
	}
	return config.DefaultSystemPrompt
}

func (s *MemoryService) buildProfileText(ctx context.Context, rt builderRuntime, msg entity.Message, win []entity.Message, botID string) string {
	var sb strings.Builder
	sb.WriteString("## 会话画像\n")
	if msg.GroupID != "" {
		if prof, ok := s.profiles.GetOrLoad(ctx, msg.GroupID); ok && prof != nil {
			sb.WriteString("【群信息】\n")
			fmt.Fprintf(&sb, "群 ID：%s\n", msg.GroupID)
			if prof.Culture != "" {
				sb.WriteString("群文化：")
				sb.WriteString(prof.Culture)
				sb.WriteString("\n")
			}
			if prof.ActiveHours != "" {
				sb.WriteString("活跃时段：")
				sb.WriteString(prof.ActiveHours)
				sb.WriteString("\n")
			}
			if len(prof.Topics) > 0 {
				sb.WriteString("主要话题：")
				sb.WriteString(strings.Join(prof.Topics, "、"))
				sb.WriteString("\n")
			}
			if len(prof.Rules) > 0 {
				sb.WriteString("群规：")
				sb.WriteString(strings.Join(prof.Rules, "；"))
				sb.WriteString("\n")
			}
			if len(prof.Atmosphere) > 0 {
				sb.WriteString("氛围：")
				sb.WriteString(strings.Join(prof.Atmosphere, "、"))
				sb.WriteString("\n")
			}
		}
		if jargon, err := s.store.ListConfirmedJargon(ctx, msg.GroupID); err == nil && len(jargon) > 0 {
			if n := rt.jargonCap(); len(jargon) > n {
				jargon = jargon[:n]
			}
			sb.WriteString("【群内黑话】\n")
			sb.WriteString(strings.Join(jargon, "；"))
			sb.WriteString("\n")
		} else if err != nil {
			logger.Warn("查询群黑话失败", logger.S("group_id", msg.GroupID), logger.Err(err))
		}
		if members := windowMembers(win, botID); len(members) > 0 {
			names := windowSenderNames(win, msg)
			sb.WriteString("【成员事实】\n")
			for _, uid := range members {
				facts, err := s.store.ListMemberFacts(ctx, msg.GroupID, uid)
				if err != nil {
					logger.Warn("查询成员事实失败", logger.S("group_id", msg.GroupID), logger.S("user_id", uid), logger.Err(err))
					continue
				}
				if len(facts) == 0 {
					continue
				}
				if n := rt.factsPerMember(); len(facts) > n {
					facts = facts[:n]
				}
				fmt.Fprintf(&sb, "%s：%s\n", formatSpeaker(uid, names[uid]), strings.Join(facts, "；"))
			}
		}
	} else {
		fmt.Fprintf(&sb, "用户 ID：%s\n", msg.UserID)
		if facts, err := s.store.ListMemberFacts(ctx, "", msg.UserID); err == nil && len(facts) > 0 {
			if n := rt.factsPerMember(); len(facts) > n {
				facts = facts[:n]
			}
			sb.WriteString("用户事实：")
			sb.WriteString(strings.Join(facts, "；"))
			sb.WriteString("\n")
		} else if err != nil {
			logger.Warn("查询用户事实失败", logger.S("user_id", msg.UserID), logger.Err(err))
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (s *MemoryService) buildSummaryText(ctx context.Context, chatID string) string {
	sums := s.GetSummaries(ctx, chatID)
	var sb strings.Builder
	sb.WriteString("## 历史摘要\n")
	if len(sums) == 0 {
		sb.WriteString("（暂无历史摘要）")
		return sb.String()
	}
	for _, sum := range sums {
		sb.WriteString(sum.Text)
		sb.WriteString("\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

func toChatMessage(m entity.Message, botID string) entity.ChatMessage {
	role := entity.RoleUser
	if botID != "" && m.UserID == botID {
		role = entity.RoleAssistant
	}
	return entity.ChatMessage{Role: role, Parts: []entity.ContentPart{{Type: entity.PartTypeText, Text: speakerText(m)}}}
}

func speakerText(m entity.Message) string {
	if m.MessageType != "group" || m.UserID == "" {
		return m.ForLLM()
	}
	return "[" + formatSpeaker(m.UserID, m.SenderName) + "]: " + m.ForLLM()
}

func formatSpeaker(uid, name string) string {
	clean := strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(name))
	if clean == "" || clean == uid {
		return uid
	}
	return uid + "(" + clean + ")"
}

func windowMembers(win []entity.Message, botID string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, m := range win {
		if m.UserID == "" || (botID != "" && m.UserID == botID) || seen[m.UserID] {
			continue
		}
		seen[m.UserID] = true
		out = append(out, m.UserID)
	}
	return out
}

func windowSenderNames(win []entity.Message, cur entity.Message) map[string]string {
	names := make(map[string]string)
	collect := func(m entity.Message) {
		if m.SenderName != "" {
			names[m.UserID] = m.SenderName
		}
	}
	for _, m := range win {
		collect(m)
	}
	collect(cur)
	return names
}

func (rt builderRuntime) jargonCap() int {
	if rt.prompt.JargonCap <= 0 {
		return config.DefaultJargonCap
	}
	return rt.prompt.JargonCap
}

func (rt builderRuntime) factsPerMember() int {
	if rt.prompt.FactsPerMember <= 0 {
		return config.DefaultFactsPerMember
	}
	return rt.prompt.FactsPerMember
}

func (rt builderRuntime) describeRecentRounds() int {
	if rt.prompt.DescribeRecentRounds <= 0 {
		return config.DefaultDescribeRecentRounds
	}
	return rt.prompt.DescribeRecentRounds
}

func (rt builderRuntime) describePerTurnCap() int {
	if rt.prompt.DescribePerTurnCap <= 0 {
		return config.DefaultDescribePerTurnCap
	}
	return rt.prompt.DescribePerTurnCap
}
