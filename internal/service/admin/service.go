package admin

import (
	"context"
	"os"
	"slices"
	"strings"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/service/memory"
	"plumebot/pkg/jwt"
	"plumebot/pkg/logger"
)

type clientIPCtxKey struct{}

func WithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, clientIPCtxKey{}, ip)
}

func ClientIPFrom(ctx context.Context) string {
	ip, _ := ctx.Value(clientIPCtxKey{}).(string)
	return ip
}

type Option func(*Service)

func WithPlatformDefaults(onebot entity.OneBotPlatformConfig, qqbot entity.QQBotPlatformConfig, runtimePlatform string) Option {
	return func(s *Service) {
		s.seedOneBot = onebot
		s.seedQQBot = qqbot
		s.runtimePlatform = strings.TrimSpace(runtimePlatform)
		if s.runtimePlatformConfig == "" && s.runtimePlatform != "" {
			s.runtimePlatformConfig = s.runtimePlatform
		}
	}
}

func WithRuntimePlatformConfig(name string) Option {
	return func(s *Service) {
		s.runtimePlatformConfig = strings.TrimSpace(name)
	}
}

func WithQRProviders(providers ...domain.QRConnectProvider) Option {
	return func(s *Service) {
		if s.qrProviders == nil {
			s.qrProviders = make(map[string]domain.QRConnectProvider)
		}
		for _, p := range providers {
			if p != nil && strings.TrimSpace(p.Platform()) != "" {
				s.qrProviders[strings.TrimSpace(p.Platform())] = p
			}
		}
	}
}

func WithEnvLookup(fn func(string) string) Option {
	return func(s *Service) {
		s.envLookup = fn
	}
}

func WithRuntimeReloader(reloader domain.AgentRuntimeReloader) Option {
	return func(s *Service) {
		s.reloader = reloader
	}
}

func WithGroupConfigInvalidator(inv domain.GroupConfigInvalidator) Option {
	return func(s *Service) {
		s.groupCfgInv = inv
	}
}

func WithAvailableTools(tools []entity.AvailableTool) Option {
	return func(s *Service) {
		copied := make([]entity.AvailableTool, len(tools))
		copy(copied, tools)
		s.availableTools = copied
		s.availableToolSet = buildToolSet(copied)
	}
}

func WithDirectorySyncer(syncer domain.DirectorySyncer) Option {
	return func(s *Service) {
		s.dirSyncer = syncer
	}
}

func WithDirectorySyncClock(nowFn func() time.Time) Option {
	return func(s *Service) {
		s.syncLimiter = newDirectorySyncLimiter(nowFn)
	}
}

// Service 提供管理后台配置与运行态读写服务。
type Service struct {
	store            domain.Storage
	mem              domain.GroupProfileInvalidator
	groupCfgInv      domain.GroupConfigInvalidator
	win              domain.SessionWindowReader
	sum              domain.SessionSummaryReader
	reloader         domain.AgentRuntimeReloader
	mgr              *jwt.Manager
	seedOneBot            entity.OneBotPlatformConfig
	seedQQBot             entity.QQBotPlatformConfig
	runtimePlatform       string
	runtimePlatformConfig string
	envLookup             func(string) string
	availableTools   []entity.AvailableTool
	availableToolSet map[string]struct{}
	qrProviders      map[string]domain.QRConnectProvider
	qrMgr            *qrSessionManager
	dirSyncer        domain.DirectorySyncer
	syncLimiter      *directorySyncLimiter
}

func NewService(store domain.Storage, mem *memory.MemoryService, mgr *jwt.Manager, opts ...Option) *Service {
	defTools := defaultAvailableTools()
	svc := &Service{
		store:            store,
		mem:              mem,
		win:              mem,
		sum:              mem,
		mgr:              mgr,
		envLookup:        os.Getenv,
		availableTools:   defTools,
		availableToolSet: buildToolSet(defTools),
		qrProviders:      make(map[string]domain.QRConnectProvider),
		qrMgr:            newQRSessionManager(maxActiveQRSessions, defaultQRSessionTTL),
		syncLimiter:      newDirectorySyncLimiter(time.Now),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(svc)
		}
	}
	return svc
}

func defaultAvailableTools() []entity.AvailableTool {
	return []entity.AvailableTool{
		{Name: "forget_fact", Description: "删除一条之前记住的关于某群成员的事实"},
		{Name: "group_kick", Description: "将某位群成员移出本群（高危，需群管开关与管理员权限）"},
		{Name: "group_mute", Description: "将某位群成员禁言指定时长（高危，需群管开关与管理员权限）"},
		{Name: "group_set_card", Description: "修改某位群成员的群名片（需群管开关与管理员权限）"},
		{Name: "group_unmute", Description: "解除某位群成员的禁言（需群管开关与管理员权限）"},
		{Name: "learn_jargon", Description: "学习一条群聊黑话或梗（进入待审核队列）"},
		{Name: "recall_memory", Description: "根据当前会话权限检索历史对话与归档纪要"},
		{Name: "store_fact", Description: "记住一条关于某位群成员的长期事实"},
	}
}

func buildToolSet(tools []entity.AvailableTool) map[string]struct{} {
	set := make(map[string]struct{}, len(tools))
	for _, t := range tools {
		if name := strings.TrimSpace(t.Name); name != "" {
			set[name] = struct{}{}
		}
	}
	return set
}

func (s *Service) effectiveAvailableTools() []entity.AvailableTool {
	if s.availableTools == nil {
		return defaultAvailableTools()
	}
	return slices.Clone(s.availableTools)
}

func (s *Service) effectiveAvailableToolSet() map[string]struct{} {
	if s.availableToolSet != nil {
		return s.availableToolSet
	}
	return buildToolSet(s.effectiveAvailableTools())
}

func (s *Service) audit(ctx context.Context, by, resource, target string) {
	logger.From(ctx).Info("admin config changed",
		logger.S("admin_identity", by),
		logger.S("resource", resource),
		logger.S("target", target),
		logger.S("ip", ClientIPFrom(ctx)))
}

func (s *Service) issueToken(username string) (*entity.AuthResult, error) {
	tok, expiresAt, err := s.mgr.Sign(username)
	if err != nil {
		return nil, err
	}
	return &entity.AuthResult{Token: tok, TokenType: "Bearer", Username: username, ExpiresAt: expiresAt}, nil
}