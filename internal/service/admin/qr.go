package admin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/config"
)

const (
	maxActiveQRSessions = 16
	defaultQRSessionTTL = 5 * time.Minute
)

type qrSession struct {
	id          string
	mode        string // "update" | "create"
	platform    string
	configName  string
	displayName string
	sandbox     bool
	webuiURL    string
	webuiToken  string
	status      entity.QRConnectStatus
	message     string
	expiresAt   int64
	provider    domain.QRConnectProvider
	handle      any
}

type qrSessionManager struct {
	mu       sync.Mutex
	maxCount int
	ttl      time.Duration
	now      func() time.Time
	sessions map[string]*qrSession
}

func newQRSessionManager(maxCount int, ttl time.Duration) *qrSessionManager {
	if maxCount <= 0 {
		maxCount = maxActiveQRSessions
	}
	if ttl <= 0 {
		ttl = defaultQRSessionTTL
	}
	return &qrSessionManager{
		maxCount: maxCount,
		ttl:      ttl,
		now:      time.Now,
		sessions: make(map[string]*qrSession),
	}
}

func (m *qrSessionManager) pruneExpiredLocked(nowUnix int64) {
	for id, sess := range m.sessions {
		if sess.expiresAt > 0 && nowUnix >= sess.expiresAt {
			if sess.provider != nil && sess.handle != nil {
				sess.provider.Cleanup(sess.handle)
			}
			delete(m.sessions, id)
		}
	}
}

func (m *qrSessionManager) put(sess *qrSession) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	nowUnix := m.now().Unix()
	m.pruneExpiredLocked(nowUnix)
	if len(m.sessions) >= m.maxCount {
		return entity.ValidationErrorf("当前活跃扫码会话已达上限（%d），请稍后重试或关闭旧弹窗", m.maxCount)
	}
	m.sessions[sess.id] = sess
	return nil
}

func (m *qrSessionManager) get(id string) (*qrSession, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneExpiredLocked(m.now().Unix())
	sess, ok := m.sessions[id]
	if !ok {
		return nil, false
	}
	cp := *sess
	return &cp, true
}

func (m *qrSessionManager) removeAndCleanup(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[id]
	if !ok {
		return false
	}
	if sess.provider != nil && sess.handle != nil {
		sess.provider.Cleanup(sess.handle)
	}
	delete(m.sessions, id)
	return true
}

// StartQRConnect 发起平台二维码绑定或登录会话。
func (s *Service) StartQRConnect(ctx context.Context, _ string, in entity.QRConnectStartRequest) (*entity.QRSessionView, error) {
	if err := s.ensurePlatformPoolSeeded(ctx); err != nil {
		return nil, err
	}

	mode := strings.TrimSpace(in.Mode)
	if mode == "" {
		mode = "update"
	}
	if mode != "update" && mode != "create" {
		return nil, entity.ValidationErrorf("不支持的扫码模式 %q", mode)
	}

	configName := strings.TrimSpace(in.ConfigName)
	if err := validatePlatformConfigName(configName); err != nil {
		return nil, err
	}

	var platform string
	var displayName string
	var target entity.QRConnectTarget
	target.ConfigName = configName

	if mode == "create" {
		platform = strings.TrimSpace(in.Platform)
		if platform != entity.PlatformQQBot {
			return nil, entity.ValidationErrorf("扫码新建仅支持 qqbot 平台")
		}
		if _, err := s.store.GetPlatformConfig(ctx, configName); err == nil {
			return nil, entity.ConflictErrorf("平台配置 %q 已存在", configName)
		} else if !errors.Is(err, entity.ErrNotFound) {
			return nil, err
		}
		displayName = strings.TrimSpace(in.DisplayName)
		if displayName == "" {
			displayName = configName
		}
		if utf8.RuneCountInString(displayName) > maxPlatformConfigNameLen {
			return nil, entity.ValidationErrorf("display_name 不能超过 %d 字符", maxPlatformConfigNameLen)
		}
		target.Sandbox = in.Sandbox
	} else {
		existing, err := s.store.GetPlatformConfig(ctx, configName)
		if err != nil {
			return nil, err
		}
		platform = existing.Platform
		displayName = existing.DisplayName
		if platform == entity.PlatformQQBot {
			target.Sandbox = existing.QQBot.Sandbox
		} else if platform == entity.PlatformOneBot {
			webuiURL := strings.TrimSpace(in.WebUIURL)
			if webuiURL == "" {
				webuiURL = strings.TrimSpace(existing.OneBot.WebUIURL)
			}
			if webuiURL != "" && !isValidHTTPURL(webuiURL) {
				return nil, entity.ValidationErrorf("onebot.webui_url 非法（需为 http:// 或 https:// 地址）")
			}
			webuiToken := strings.TrimSpace(in.WebUIToken)
			if webuiToken == "" {
				if envTok, _ := config.LookupPlatformConfigEnv(config.EnvOneBotWebUITokenPrefix, configName, "", "", s.lookupEnv); envTok != "" {
					webuiToken = envTok
				} else {
					webuiToken = strings.TrimSpace(existing.OneBot.WebUIToken)
				}
			}
			target.WebUIURL = webuiURL
			target.WebUIToken = webuiToken
		}
	}

	provider, ok := s.qrProviders[platform]
	if !ok || provider == nil {
		return nil, entity.ValidationErrorf("平台 %q 暂未启用扫码连接能力", platform)
	}

	startRes, err := provider.Start(ctx, target)
	if err != nil {
		return nil, err
	}

	expiresAt := startRes.ExpiresAt
	if expiresAt <= 0 {
		expiresAt = time.Now().Add(defaultQRSessionTTL).Unix()
	}
	sid, err := newQRSessionID()
	if err != nil {
		provider.Cleanup(startRes.Handle)
		return nil, err
	}

	sess := &qrSession{
		id:          sid,
		mode:        mode,
		platform:    platform,
		configName:  configName,
		displayName: displayName,
		sandbox:     target.Sandbox,
		webuiURL:    target.WebUIURL,
		webuiToken:  strings.TrimSpace(in.WebUIToken),
		status:      entity.QRStatusPending,
		message:     startRes.Message,
		expiresAt:   expiresAt,
		provider:    provider,
		handle:      startRes.Handle,
	}
	if err := s.qrMgr.put(sess); err != nil {
		provider.Cleanup(startRes.Handle)
		return nil, err
	}

	return &entity.QRSessionView{
		SessionID:  sess.id,
		Platform:   sess.platform,
		ConfigName: sess.configName,
		Mode:       sess.mode,
		Status:     sess.status,
		Message:    sess.message,
		QRImage:    startRes.QRImage,
		QRURL:      startRes.QRURL,
		ExpiresAt:  sess.expiresAt,
	}, nil
}

// PollQRConnect 轮询扫码状态；授权/登录成功后原子落库并返回脱敏视图。
func (s *Service) PollQRConnect(ctx context.Context, by, sessionID string) (*entity.QRSessionPollView, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, entity.ErrNotFound
	}
	sess, ok := s.qrMgr.get(sessionID)
	if !ok {
		return nil, entity.ErrNotFound
	}

	res, err := sess.provider.Poll(ctx, sess.handle)
	if err != nil {
		return nil, err
	}

	switch res.Status {
	case entity.QRStatusExpired:
		s.qrMgr.removeAndCleanup(sessionID)
		return &entity.QRSessionPollView{
			SessionID:  sess.id,
			Platform:   sess.platform,
			ConfigName: sess.configName,
			Status:     entity.QRStatusExpired,
			Message:    res.Message,
			ExpiresAt:  sess.expiresAt,
		}, nil
	case entity.QRStatusSucceeded, entity.QRStatusAlreadyLoggedIn:
		defer s.qrMgr.removeAndCleanup(sessionID)

		saved, restartReq, saveErr := s.persistQRSuccess(ctx, by, sess, res)
		if saveErr != nil {
			return nil, saveErr
		}
		return &entity.QRSessionPollView{
			SessionID:       sess.id,
			Platform:        sess.platform,
			ConfigName:      sess.configName,
			Status:          res.Status,
			Message:         res.Message,
			ExpiresAt:       sess.expiresAt,
			AccountHint:     res.AccountHint,
			Config:          saved,
			RestartRequired: restartReq,
		}, nil
	default:
		return &entity.QRSessionPollView{
			SessionID:   sess.id,
			Platform:    sess.platform,
			ConfigName:  sess.configName,
			Status:      res.Status,
			Message:     res.Message,
			ExpiresAt:   sess.expiresAt,
			AccountHint: res.AccountHint,
		}, nil
	}
}

// CancelQRConnect 取消并释放扫码会话资源。
func (s *Service) CancelQRConnect(_ context.Context, sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return entity.ErrNotFound
	}
	if !s.qrMgr.removeAndCleanup(sessionID) {
		return entity.ErrNotFound
	}
	return nil
}

func (s *Service) persistQRSuccess(ctx context.Context, by string, sess *qrSession, res entity.QRPollResult) (*entity.PlatformConfigView, bool, error) {
	now := time.Now().Unix()
	switch sess.platform {
	case entity.PlatformQQBot:
		if sess.mode == "create" {
			next := entity.PlatformConfig{
				Name:        sess.configName,
				DisplayName: sess.displayName,
				Platform:    entity.PlatformQQBot,
				QQBot: entity.QQBotPlatformConfig{
					AppID:        strings.TrimSpace(res.AppID),
					ClientSecret: strings.TrimSpace(res.ClientSecret),
					Sandbox:      sess.sandbox,
				},
				CreatedAt: now,
				UpdatedAt: now,
			}
			if err := s.store.CreatePlatformConfig(ctx, next); err != nil {
				return nil, false, err
			}
		} else {
			existing, err := s.store.GetPlatformConfig(ctx, sess.configName)
			if err != nil {
				return nil, false, err
			}
			next := *existing
			next.QQBot.AppID = strings.TrimSpace(res.AppID)
			next.QQBot.ClientSecret = strings.TrimSpace(res.ClientSecret)
			next.UpdatedAt = now
			if err := s.store.UpsertPlatformConfig(ctx, next); err != nil {
				return nil, false, err
			}
		}
	case entity.PlatformOneBot:
		existing, err := s.store.GetPlatformConfig(ctx, sess.configName)
		if err != nil {
			return nil, false, err
		}
		next := *existing
		if selfID := strings.TrimSpace(res.SelfID); selfID != "" && isPositiveDigits(selfID) {
			next.OneBot.SelfID = selfID
		}
		if sess.webuiURL != "" {
			next.OneBot.WebUIURL = sess.webuiURL
		}
		if sess.webuiToken != "" {
			next.OneBot.WebUIToken = sess.webuiToken
		}
		next.UpdatedAt = now
		if err := s.store.UpsertPlatformConfig(ctx, next); err != nil {
			return nil, false, err
		}
	}

	s.audit(ctx, by, "platform_config_qr", sess.configName)
	restartRequired, err := s.isPlatformConfigRestartRequired(ctx, sess.configName)
	if err != nil {
		return nil, false, err
	}
	view, err := s.GetPlatformConfig(ctx, sess.configName)
	if err != nil {
		return nil, restartRequired, err
	}
	return view, restartRequired, nil
}

func newQRSessionID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
