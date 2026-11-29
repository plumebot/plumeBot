package event

import (
	"context"
	"errors"
	"strconv"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/service/agent"
	"plumebot/internal/service/memory"
	"plumebot/internal/service/plugin"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
)

// Option 配置 EventService 内部治理参数（如限流器边界与可控时钟，供压测与单测注入）。
type Option func(*eventOptions)

type eventOptions struct {
	rlOpts []rateLimiterOption
}

// WithRateLimiterBounds 设置消息限流器缓存的 IdleTTL 与最大会话桶数。
func WithRateLimiterBounds(idleTTL time.Duration, maxEntries int) Option {
	return func(o *eventOptions) {
		o.rlOpts = append(o.rlOpts, withRateLimiterBounds(idleTTL, maxEntries))
	}
}

// WithRateLimiterClock 为消息限流器注入可控时钟函数。
func WithRateLimiterClock(nowFn func() time.Time) Option {
	return func(o *eventOptions) {
		o.rlOpts = append(o.rlOpts, withRateLimiterClock(nowFn))
	}
}

// EventService 是顶层事件调度编排，组合所有子 service。
type EventService struct {
	agent         *agent.AgentService
	memory        *memory.MemoryService
	plugin        *plugin.PluginService
	control       domain.Control
	scheduler     *PluginScheduler
	rateLimiter   *rateLimiter
	botID         string // bot 自身 QQ 号（BuildMessages 的 assistant 角色映射 + bot 回复 UserID）
	botName       string // bot 展示名（cfg.Bot.Name，空兜底 DefaultBotName）：bot 自身回复的 SenderName，上下文渲染为 botID(botName)
	msgChain      Handler
	outboundChain OutboundHandler
}

// SetScheduler 注入插件定时计划调度器（可选，nil 时命令层忽略并告警 Schedules）。
func (s *EventService) SetScheduler(sch *PluginScheduler) {
	s.scheduler = sch
}

// RateLimiterLen 返回当前会话限流器缓存中的驻留桶数量。
func (s *EventService) RateLimiterLen() int {
	if s == nil || s.rateLimiter == nil || s.rateLimiter.limit == nil {
		return 0
	}
	return s.rateLimiter.limit.Len()
}

// PurgeExpiredRateLimiters 主动清扫已超过 IdleTTL 的闲置会话限流桶，返回清理数量。
func (s *EventService) PurgeExpiredRateLimiters() int {
	if s == nil || s.rateLimiter == nil || s.rateLimiter.limit == nil {
		return 0
	}
	return s.rateLimiter.limit.PurgeExpired()
}

// NewEventService 创建 EventService，注入全部子 service 与中间件配置。
// botID 为 bot 自身 QQ 号（cfg.Bot.SelfID），空值退化为「窗口内 bot 消息渲染为 user 角色」；
// botName 为 bot 展示名（cfg.Bot.Name），空 → config.DefaultBotName，用作 bot 自身回复的
// SenderName（见 botReplyMessage：渲染进上下文时使用复合标识 botID(botName)）。
// 入站消息管线顺序固定为：日志 → 限流 → 敏感词 → 末端处理；
// Agent 出站管线顺序固定为：剥除说话人前缀 → 空回复守卫 → 载荷组装 → 发送。
func NewEventService(
	agent *agent.AgentService,
	memory *memory.MemoryService,
	plugin *plugin.PluginService,
	control domain.Control,
	mwCfg config.MiddlewareConfig,
	botID string,
	botName string,
	opts ...Option,
) *EventService {
	if botName == "" {
		botName = config.DefaultBotName
	}
	var cfg eventOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	rl := newRateLimiter(mwCfg.RateLimit, cfg.rlOpts...)
	s := &EventService{
		agent:       agent,
		memory:      memory,
		plugin:      plugin,
		control:     control,
		rateLimiter: rl,
		botID:       botID,
		botName:     botName,
	}
	mws := []Middleware{
		logMiddleware,
		rateLimitMiddleware(rl),
		sensitiveWordMiddleware(newSensitiveWordFilter(mwCfg.SensitiveWords)),
	}
	outMws := []OutboundMiddleware{
		stripSpeakerPrefixMiddleware(botID, botName),
		emptyReplyMiddleware,
		buildAgentReplyMiddleware,
	}
	s.msgChain = chain(mws, s.tail)
	s.outboundChain = chainOutbound(outMws, sendOutbound)
	return s
}

// tail 是消息管线的末端处理：持久化消息（写入上下文窗口 + SQLite），
// 窗口满时触发 P3-003 异步窗口压缩；随后命令分支（/开头 → 插件分发，P4-002，
// 命令消息短路绕过触发判断，插件回复经 Sender 发送，B-017，架构 §10.2）；
// 最后对普通消息走回复闭环 respond（触发判断 → 组装 → Agent 推理 → 回复，P6-002）。
func (s *EventService) tail(ctx context.Context, msg entity.Message) error {
	full, err := s.memory.PersistMessage(ctx, msg)
	if err != nil {
		return err
	}
	if full {
		s.memory.Compress(ctx, msg)
	}
	handled, err := s.dispatchCommand(ctx, msg)
	if err != nil {
		return err
	}
	if handled {
		return nil // 命令消息已走插件分支，绕过触发判断
	}
	return s.respond(ctx, msg)
}

// respond 是普通消息的回复闭环（P6-002，架构 §14.4）：
// 触发判断 → 拼 prompt（BuildMessages）→ Agent 推理（GenerateReply，记忆工具经 ctx
// 会话身份写入 member_facts/group_jargon）→ 经 ctx 内 domain.Sender 发送（B-003）
// → 发送成功后窗口追加 bot 回复 + OnReplied 记账（B-038：移出 judge 触发点，防重复记账）。
// 任何一步失败保守忽略（不发送、不记账），管线不报错；Agent 故障时 bot 保持沉默。
func (s *EventService) respond(ctx context.Context, msg entity.Message) error {
	d, err := s.control.ShouldReply(ctx, msg)
	if err != nil {
		logOutcome(ctx, msg, OutcomeControlError, logger.Err(err))
		return nil
	}
	if !d.Reply {
		// 未触发也属正常结局（架构 §17.4：Info，从 Debug 升 Info 保证结局账本完整）。
		logOutcome(ctx, msg, OutcomeNotTriggered, logger.S("reason", string(d.Reason)))
		return nil
	}
	if _, ok := domain.SenderFrom(ctx); !ok {
		logOutcome(ctx, msg, OutcomeNoSender)
		return nil
	}

	// 会话身份注入 ctx：记忆工具（store_fact/learn_jargon/forget_fact）经 entity.SessionFrom 确定记忆归属。
	sctx := entity.WithSession(ctx, entity.Session{GroupID: msg.GroupID, UserID: msg.UserID})
	msgs, err := s.memory.BuildMessages(sctx, msg, s.botID)
	if err != nil {
		logOutcome(ctx, msg, OutcomePromptFail, logger.Err(err))
		return nil
	}
	// 仅在实际进入 Agent 前创建本轮统计，工具终态观察者可被并发调用。
	stats := &recallCallStats{}
	sctx = domain.WithRecallCallObserver(sctx, stats.observe)
	reply, err := s.agent.GenerateReply(sctx, msgs)
	if err != nil {
		logOutcome(ctx, msg, OutcomeAgentFail, append(stats.fields(), logger.Err(err))...)
		return nil
	}

	// 出站加工与发送（剥除复读前缀 → 空回复守卫 → 载荷组装 → Sender 发送）。
	// 发送失败或空回复短路 = bot 未说话，不记账、不追加窗口。
	draft := &ReplyDraft{Trigger: msg, Text: reply}
	if err := s.outboundChain(ctx, draft); err != nil {
		if errors.Is(err, errEmptyReply) {
			logOutcome(ctx, msg, OutcomeEmptyReply, stats.fields()...)
			return nil
		}
		logOutcome(ctx, msg, OutcomeSendFail, append(stats.fields(), logger.Err(err))...)
		return nil
	}

	// 发送成功：将出站清洗后的文本追加窗口并持久化到触发消息所属会话（私聊下 bot 回复的作者是 botID，
	// 按自身 SessionKey 会另起 "private:"+botID 孤立会话，须显式并入用户会话）+ OnReplied 记账（B-038）。
	// 发送成功之后的持久化/记账失败属次要故障，单独 Warn，主结局 agent_replied 保留一行 Info。
	botMsg := s.botReplyMessage(msg, draft.Text)
	if full, err := s.memory.PersistMessageToSession(ctx, msg.SessionKey(), botMsg); err != nil {
		logger.From(ctx).Warn("bot 回复持久化失败",
			logger.S("group_id", msg.GroupID), logger.Err(err))
	} else if full {
		s.memory.Compress(ctx, msg) // 压缩触发消息所属会话（bot 回复已并入该会话）
	}
	if err := s.control.OnReplied(ctx, msg); err != nil {
		logger.From(ctx).Warn("回复状态记录失败",
			logger.S("group_id", msg.GroupID), logger.S("user_id", msg.UserID), logger.Err(err))
	}
	logOutcome(ctx, msg, OutcomeAgentReplied, append(stats.fields(), logger.S("reason", string(d.Reason)))...)
	return nil
}

// botReplyMessage 构造 bot 自身回复的 entity.Message（窗口追加 + SQLite 持久化）。
// MessageID 用合成 ID（"self:"+UnixNano）：messages.message_id 全局唯一 + INSERT OR IGNORE，
// 空串会被丢弃/互相覆盖（B-041 相邻边角，仅 bot 回复侧根修；入站 message_id=0 根修仍归 B-041）。
// SenderName 填 bot 展示名（NewEventService 兜底 DefaultBotName）：bot 自身消息进窗口后再组装时
// 渲染为 [botID(名称)]: 内容 而非纯 [QQ号]: 内容（speakerText 复合标识，见架构 §6）。
// 注意：私聊下 UserID=botID 使 SessionKey() 派生 "private:"+botID，持久化须经
// PersistMessageToSession 显式并入触发消息（用户）的会话，否则 bot 回复永远进不了对话窗（见 respond）。
func (s *EventService) botReplyMessage(msg entity.Message, reply string) entity.Message {
	return entity.Message{
		MessageID:   "self:" + strconv.FormatInt(time.Now().UnixNano(), 10),
		GroupID:     msg.GroupID,
		UserID:      s.botID,
		SenderName:  s.botName,
		Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: reply}},
		Timestamp:   time.Now().Unix(),
		MessageType: msg.MessageType,
		Mentioned:   false,
	}
}

// sendReply 经 ctx 内 Sender 发送回复载荷；无 Sender 时告警跳过（不报错）。
// 供插件命令分支复用（B-017）；Agent 分支在 respond 内自行 fail-fast 检查后调用 Sender。
func (s *EventService) sendReply(ctx context.Context, r entity.Reply) error {
	sender, ok := domain.SenderFrom(ctx)
	if !ok {
		logger.From(ctx).Warn("缺少回复发送能力（Sender 未注入），跳过回复")
		return nil
	}
	return sender.Send(ctx, r)
}

// HandleMessage 处理消息事件：走「日志 → 限流 → 敏感词 → 末端」管线。
func (s *EventService) HandleMessage(ctx context.Context, msg entity.Message) error {
	return s.msgChain(ctx, msg)
}

// HandleNotice 处理通知事件。第一阶段返回 nil。
func (s *EventService) HandleNotice(_ context.Context, _ entity.Event) error {
	return nil
}
