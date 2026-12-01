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

type Option func(*eventOptions)

type eventOptions struct {
	rlOpts []rateLimiterOption
}

func WithRateLimiterBounds(idleTTL time.Duration, maxEntries int) Option {
	return func(o *eventOptions) {
		o.rlOpts = append(o.rlOpts, withRateLimiterBounds(idleTTL, maxEntries))
	}
}

func WithRateLimiterClock(nowFn func() time.Time) Option {
	return func(o *eventOptions) {
		o.rlOpts = append(o.rlOpts, withRateLimiterClock(nowFn))
	}
}

// EventService 编排入站消息处理与出站回复流程。
type EventService struct {
	agent         *agent.AgentService
	memory        *memory.MemoryService
	plugin        *plugin.PluginService
	control       domain.Control
	scheduler     *PluginScheduler
	rateLimiter   *rateLimiter
	botID         string
	botName       string
	msgChain      Handler
	outboundChain OutboundHandler
}

func (s *EventService) SetScheduler(sch *PluginScheduler) {
	s.scheduler = sch
}

func (s *EventService) RateLimiterLen() int {
	if s == nil || s.rateLimiter == nil || s.rateLimiter.limit == nil {
		return 0
	}
	return s.rateLimiter.limit.Len()
}

func (s *EventService) PurgeExpiredRateLimiters() int {
	if s == nil || s.rateLimiter == nil || s.rateLimiter.limit == nil {
		return 0
	}
	return s.rateLimiter.limit.PurgeExpired()
}

// NewEventService 创建事件编排服务并组装入站与出站中间件链。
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
		return nil
	}
	return s.respond(ctx, msg)
}

func (s *EventService) respond(ctx context.Context, msg entity.Message) error {
	d, err := s.control.ShouldReply(ctx, msg)
	if err != nil {
		logOutcome(ctx, msg, OutcomeControlError, logger.Err(err))
		return nil
	}
	if !d.Reply {
		logOutcome(ctx, msg, OutcomeNotTriggered, logger.S("reason", string(d.Reason)))
		return nil
	}
	if _, ok := domain.SenderFrom(ctx); !ok {
		logOutcome(ctx, msg, OutcomeNoSender)
		return nil
	}

	sctx := entity.WithSession(ctx, entity.Session{GroupID: msg.GroupID, UserID: msg.UserID})
	msgs, err := s.memory.BuildMessages(sctx, msg, s.botID)
	if err != nil {
		logOutcome(ctx, msg, OutcomePromptFail, logger.Err(err))
		return nil
	}
	stats := &recallCallStats{}
	sctx = domain.WithRecallCallObserver(sctx, stats.observe)
	reply, err := s.agent.GenerateReply(sctx, msgs)
	if err != nil {
		logOutcome(ctx, msg, OutcomeAgentFail, append(stats.fields(), logger.Err(err))...)
		return nil
	}

	draft := &ReplyDraft{Trigger: msg, Text: reply}
	if err := s.outboundChain(ctx, draft); err != nil {
		if errors.Is(err, errEmptyReply) {
			logOutcome(ctx, msg, OutcomeEmptyReply, stats.fields()...)
			return nil
		}
		logOutcome(ctx, msg, OutcomeSendFail, append(stats.fields(), logger.Err(err))...)
		return nil
	}

	// 私聊下 bot 回复须显式写入触发用户所属会话，避免落入孤立会话
	botMsg := s.botReplyMessage(msg, draft.Text)
	if full, err := s.memory.PersistMessageToSession(ctx, msg.SessionKey(), botMsg); err != nil {
		logger.From(ctx).Warn("bot 回复持久化失败",
			logger.S("group_id", msg.GroupID), logger.Err(err))
	} else if full {
		s.memory.Compress(ctx, msg)
	}
	if err := s.control.OnReplied(ctx, msg); err != nil {
		logger.From(ctx).Warn("回复状态记录失败",
			logger.S("group_id", msg.GroupID), logger.S("user_id", msg.UserID), logger.Err(err))
	}
	logOutcome(ctx, msg, OutcomeAgentReplied, append(stats.fields(), logger.S("reason", string(d.Reason)))...)
	return nil
}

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

func (s *EventService) sendReply(ctx context.Context, r entity.Reply) error {
	sender, ok := domain.SenderFrom(ctx)
	if !ok {
		logger.From(ctx).Warn("缺少回复发送能力（Sender 未注入），跳过回复")
		return nil
	}
	return sender.Send(ctx, r)
}

// HandleMessage 执行入站消息处理管线。
func (s *EventService) HandleMessage(ctx context.Context, msg entity.Message) error {
	return s.msgChain(ctx, msg)
}

// HandleNotice 处理通知事件。
func (s *EventService) HandleNotice(_ context.Context, _ entity.Event) error {
	return nil
}
