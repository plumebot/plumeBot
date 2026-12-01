package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
	"plumebot/pkg/ttlcache"
)

const (
	ModeMention = "mention"
	ModeAuto    = "auto"

	DefaultGroupConfigCacheTTL        = 30 * time.Second
	DefaultGroupConfigCacheMaxEntries = 1024
)

type Option func(*ControlService)

func WithClock(nowFn func() time.Time) Option {
	return func(s *ControlService) {
		if nowFn != nil {
			s.now = nowFn
		}
	}
}

func WithGroupConfigCacheBounds(ttl time.Duration, maxEntries int) Option {
	return func(s *ControlService) {
		s.cfgCacheTTL = ttl
		s.cfgCacheMax = maxEntries
	}
}

// refLock 为带引用计数的会话互斥锁，空闲时从锁表回收。
type refLock struct {
	mu   sync.Mutex
	refs int
}

// ControlService 负责群聊触发模式判定与状态规则评估。
type ControlService struct {
	defaultMode string
	defaults    ruleConfig
	store       domain.Storage
	now         func() time.Time

	lockMu sync.Mutex
	locks  map[string]*refLock

	cfgCacheTTL   time.Duration
	cfgCacheMax   int
	cfgFillMu     sync.Mutex // 仅保护 cfgGen 与缓存写删顺序，不包裹 DB IO
	cfgGen        uint64
	groupCfgCache *ttlcache.Cache[string, entity.GroupConfig]
}

type ruleConfig struct {
	energyMax         int
	energyCost        int
	energyRecover     int // 点/分钟
	energyThreshold   int
	cooldownSeconds   int64
	consecutiveLimit  int
	restSeconds       int64
	quietHoursStart   int // 分钟 0-1439
	quietHoursEnd     int // 分钟 0-1439
	quietHoursSet     bool
	shortMessageChars int
}

type groupState struct {
	Energy           int   `json:"energy"`
	EnergyUpdatedAt  int64 `json:"energy_updated_at"` // Unix 秒
	LastReplyAt      int64 `json:"last_reply_at"`     // Unix 秒
	ConsecutiveCount int   `json:"consecutive_count"`
	RestUntil        int64 `json:"rest_until"` // Unix 秒
}

// NewControlService 创建触发控制服务。
func NewControlService(cfg config.ControlConfig, store domain.Storage, opts ...Option) *ControlService {
	s := &ControlService{
		defaultMode: cfg.Mode,
		defaults:    newRuleConfig(cfg.State),
		store:       store,
		now:         time.Now,
		locks:       make(map[string]*refLock),
		cfgCacheTTL: DefaultGroupConfigCacheTTL,
		cfgCacheMax: DefaultGroupConfigCacheMaxEntries,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.groupCfgCache = ttlcache.New[string, entity.GroupConfig](ttlcache.Options[string, entity.GroupConfig]{
		MaxEntries: s.cfgCacheMax,
		TTL:        s.cfgCacheTTL,
		Now: func() time.Time {
			if s.now != nil {
				return s.now()
			}
			return time.Now()
		},
	})
	return s
}

func (s *ControlService) ActiveLockCount() int {
	s.lockMu.Lock()
	defer s.lockMu.Unlock()
	return len(s.locks)
}

// InvalidateGroupConfig 失效指定群的配置缓存并递增代数，防止在途查询回填旧值。
func (s *ControlService) InvalidateGroupConfig(groupID string) {
	if groupID == "" {
		return
	}
	s.cfgFillMu.Lock()
	s.cfgGen++
	s.groupCfgCache.Delete(groupID)
	s.cfgFillMu.Unlock()
}

func (s *ControlService) GroupConfigCacheLen() int {
	return s.groupCfgCache.Len()
}

func (s *ControlService) PurgeExpiredGroupConfigs() int {
	return s.groupCfgCache.PurgeExpired()
}

// ShouldReply 判断当前消息是否应触发回复。
func (s *ControlService) ShouldReply(ctx context.Context, msg entity.Message) (entity.Decision, error) {
	if msg.Mentioned {
		return entity.Decision{Reply: true, Reason: entity.DecisionReasonMentionForced}, nil
	}

	mode, p, err := s.resolveParams(ctx, msg.GroupID)
	if err != nil {
		return entity.Decision{}, err
	}
	if mode != ModeAuto {
		return entity.Decision{Reply: false, Reason: entity.DecisionReasonNotTriggered}, nil
	}
	return s.shouldReplyAuto(ctx, msg, p)
}

func (s *ControlService) shouldReplyAuto(ctx context.Context, msg entity.Message, p ruleConfig) (entity.Decision, error) {
	now := s.now()

	if utf8.RuneCountInString(msg.PlainText()) < p.shortMessageChars {
		return entity.Decision{Reply: false, Reason: entity.DecisionReasonShortMessage}, nil
	}
	if inQuietHours(p, now) {
		return entity.Decision{Reply: false, Reason: entity.DecisionReasonQuietHours}, nil
	}
	st, err := s.loadState(ctx, msg.SessionKey())
	if err != nil {
		return entity.Decision{}, err
	}
	s.recoverEnergy(&st, p, now)
	if st.Energy < p.energyThreshold {
		return entity.Decision{Reply: false, Reason: entity.DecisionReasonLowEnergy}, nil
	}
	if now.Unix() < st.RestUntil || now.Unix() < st.LastReplyAt+p.cooldownSeconds {
		return entity.Decision{Reply: false, Reason: entity.DecisionReasonCooldown}, nil
	}
	return entity.Decision{Reply: true, Reason: entity.DecisionReasonAutoPass}, nil
}

// OnReplied 在回复后更新会话精力、冷却与连续回复状态。
func (s *ControlService) OnReplied(ctx context.Context, msg entity.Message) error {
	key := msg.SessionKey()
	rl := s.lockSession(key)
	defer s.unlockSession(key, rl)

	mode, p, err := s.resolveParams(ctx, msg.GroupID)
	if err != nil {
		return err
	}
	if mode == ModeMention {
		return nil
	}
	st, err := s.loadState(ctx, key)
	if err != nil {
		return err
	}
	now := s.now()
	s.recoverEnergy(&st, p, now)

	// 休息期内不递增连续计数；超过冷却间隔则重置为 1
	if now.Unix() >= st.RestUntil {
		if now.Unix()-st.LastReplyAt >= p.cooldownSeconds {
			st.ConsecutiveCount = 1
		} else {
			st.ConsecutiveCount++
		}
		if st.ConsecutiveCount >= p.consecutiveLimit {
			st.RestUntil = now.Unix() + p.restSeconds
			st.ConsecutiveCount = 0
		}
	}

	st.Energy -= p.energyCost
	if st.Energy < 0 {
		st.Energy = 0
	}
	st.EnergyUpdatedAt = now.Unix()
	st.LastReplyAt = now.Unix()
	return s.persistState(ctx, key, st)
}

func (s *ControlService) resolveParams(ctx context.Context, groupID string) (string, ruleConfig, error) {
	if groupID == "" {
		return s.defaultMode, s.defaults, nil
	}
	if cached, ok := s.groupCfgCache.Get(groupID); ok {
		mode := s.defaultMode
		if cached.Mode != "" {
			mode = cached.Mode
		}
		return normalizeMode(mode), mergeOverrides(s.defaults, cached), nil
	}

	s.cfgFillMu.Lock()
	genBefore := s.cfgGen
	s.cfgFillMu.Unlock()

	gc, err := s.store.GetGroupConfig(ctx, groupID)
	switch {
	case err == nil:
		s.cfgFillMu.Lock()
		if s.cfgGen == genBefore {
			s.groupCfgCache.Set(groupID, *gc)
		}
		s.cfgFillMu.Unlock()

		mode := s.defaultMode
		if gc.Mode != "" {
			mode = gc.Mode
		}
		return normalizeMode(mode), mergeOverrides(s.defaults, *gc), nil
	case errors.Is(err, entity.ErrNotFound):
		// 查库期间配置已失效时跳过默认建行，重查最新配置
		s.cfgFillMu.Lock()
		changedDuringLookup := s.cfgGen != genBefore
		s.cfgFillMu.Unlock()
		if changedDuringLookup {
			s.cfgFillMu.Lock()
			genRetry := s.cfgGen
			s.cfgFillMu.Unlock()
			if latest, rerr := s.store.GetGroupConfig(ctx, groupID); rerr == nil {
				s.cfgFillMu.Lock()
				if s.cfgGen == genRetry {
					s.groupCfgCache.Set(groupID, *latest)
				}
				s.cfgFillMu.Unlock()
				mode := s.defaultMode
				if latest.Mode != "" {
					mode = latest.Mode
				}
				return normalizeMode(mode), mergeOverrides(s.defaults, *latest), nil
			} else if !errors.Is(rerr, entity.ErrNotFound) {
				return "", ruleConfig{}, rerr
			}
			return normalizeMode(s.defaultMode), s.defaults, nil
		}

		// 群首次出现时按全局默认值自动建行，落库且未失效才写缓存
		defaultGC := s.defaultGroupConfig(groupID)
		if uerr := s.store.UpsertGroupConfig(ctx, defaultGC); uerr != nil {
			logger.Warn("群配置自动建行失败", logger.S("group_id", groupID), logger.Err(uerr))
		} else {
			s.cfgFillMu.Lock()
			if s.cfgGen == genBefore {
				s.groupCfgCache.Set(groupID, defaultGC)
			}
			s.cfgFillMu.Unlock()
		}
		return normalizeMode(s.defaultMode), s.defaults, nil
	default:
		return "", ruleConfig{}, err
	}
}

func (s *ControlService) defaultGroupConfig(groupID string) entity.GroupConfig {
	return entity.GroupConfig{
		GroupID:           groupID,
		Mode:              normalizeMode(s.defaultMode),
		EnergyMax:         s.defaults.energyMax,
		EnergyCost:        s.defaults.energyCost,
		EnergyRecover:     s.defaults.energyRecover,
		EnergyThreshold:   s.defaults.energyThreshold,
		CooldownSeconds:   int(s.defaults.cooldownSeconds),
		ConsecutiveLimit:  s.defaults.consecutiveLimit,
		RestSeconds:       int(s.defaults.restSeconds),
		QuietHoursStart:   formatHM(s.defaults.quietHoursStart),
		QuietHoursEnd:     formatHM(s.defaults.quietHoursEnd),
		ShortMessageChars: s.defaults.shortMessageChars,
		GroupMgmtEnabled:  1,
	}
}

func formatHM(minute int) string {
	minute = ((minute % 1440) + 1440) % 1440
	return fmt.Sprintf("%02d:%02d", minute/60, minute%60)
}

func normalizeMode(mode string) string {
	if mode == ModeAuto {
		return ModeAuto
	}
	return ModeMention
}

func newRuleConfig(cfg config.ControlStateConfig) ruleConfig {
	d := ruleConfig{
		energyMax:         config.DefaultEnergyMax,
		energyCost:        config.DefaultEnergyCost,
		energyRecover:     config.DefaultEnergyRecover,
		energyThreshold:   config.DefaultEnergyThreshold,
		cooldownSeconds:   config.DefaultCooldownSeconds,
		consecutiveLimit:  config.DefaultConsecutiveLimit,
		restSeconds:       config.DefaultRestSeconds,
		shortMessageChars: config.DefaultShortMessageChars,
	}
	overrideInt(&d.energyMax, cfg.EnergyMax)
	overrideInt(&d.energyCost, cfg.EnergyCost)
	overrideInt(&d.energyRecover, cfg.EnergyRecover)
	overrideInt(&d.energyThreshold, cfg.EnergyThreshold)
	overrideInt64(&d.cooldownSeconds, cfg.CooldownSeconds)
	overrideInt(&d.consecutiveLimit, cfg.ConsecutiveLimit)
	overrideInt64(&d.restSeconds, cfg.RestSeconds)
	overrideInt(&d.shortMessageChars, cfg.ShortMessageChars)
	d.quietHoursStart = mustHM(config.DefaultQuietHoursStart)
	d.quietHoursEnd = mustHM(config.DefaultQuietHoursEnd)
	overrideHM(&d.quietHoursStart, cfg.QuietHoursStart)
	overrideHM(&d.quietHoursEnd, cfg.QuietHoursEnd)
	d.quietHoursSet = d.quietHoursStart != d.quietHoursEnd
	return d
}

func mergeOverrides(d ruleConfig, gc entity.GroupConfig) ruleConfig {
	overrideInt(&d.energyMax, gc.EnergyMax)
	overrideInt(&d.energyCost, gc.EnergyCost)
	overrideInt(&d.energyRecover, gc.EnergyRecover)
	overrideInt(&d.energyThreshold, gc.EnergyThreshold)
	overrideInt64(&d.cooldownSeconds, gc.CooldownSeconds)
	overrideInt(&d.consecutiveLimit, gc.ConsecutiveLimit)
	overrideInt64(&d.restSeconds, gc.RestSeconds)
	overrideInt(&d.shortMessageChars, gc.ShortMessageChars)
	overrideHM(&d.quietHoursStart, gc.QuietHoursStart)
	overrideHM(&d.quietHoursEnd, gc.QuietHoursEnd)
	d.quietHoursSet = d.quietHoursStart != d.quietHoursEnd
	return d
}

func overrideInt(dst *int, v int) {
	if v != 0 {
		*dst = v
	}
}

func overrideInt64(dst *int64, v int) {
	if v != 0 {
		*dst = int64(v)
	}
}

func overrideHM(dst *int, v string) {
	if minute, ok := parseHM(v); ok {
		*dst = minute
	}
}

func mustHM(s string) int {
	minute, ok := parseHM(s)
	if !ok {
		panic("invalid default quiet hours: " + s)
	}
	return minute
}

func parseHM(s string) (int, bool) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, false
	}
	return t.Hour()*60 + t.Minute(), true
}

func inQuietHours(p ruleConfig, now time.Time) bool {
	if !p.quietHoursSet {
		return false
	}
	cur := now.Hour()*60 + now.Minute()
	if p.quietHoursEnd < p.quietHoursStart {
		return cur >= p.quietHoursStart || cur < p.quietHoursEnd
	}
	return cur >= p.quietHoursStart && cur < p.quietHoursEnd
}

func (s *ControlService) lockSession(key string) *refLock {
	s.lockMu.Lock()
	rl, ok := s.locks[key]
	if !ok {
		rl = &refLock{}
		s.locks[key] = rl
	}
	rl.refs++
	s.lockMu.Unlock()

	// 不持 lockMu 等待 rl.mu，避免阻塞其他会话
	rl.mu.Lock()
	return rl
}

func (s *ControlService) unlockSession(key string, rl *refLock) {
	rl.mu.Unlock()

	s.lockMu.Lock()
	rl.refs--
	if rl.refs <= 0 && s.locks[key] == rl {
		delete(s.locks, key)
	}
	s.lockMu.Unlock()
}

func (s *ControlService) loadState(ctx context.Context, key string) (groupState, error) {
	var st groupState
	bs, err := s.store.GetBotState(ctx, key)
	if err != nil {
		if errors.Is(err, entity.ErrNotFound) {
			return st, nil
		}
		return st, err
	}
	if err := json.Unmarshal([]byte(bs.State), &st); err != nil {
		return st, fmt.Errorf("解析 bot_state[%s] 失败: %w", key, err)
	}
	return st, nil
}

func (s *ControlService) persistState(ctx context.Context, key string, st groupState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.store.UpsertBotState(ctx, entity.BotState{GroupID: key, State: string(b)})
}

func (s *ControlService) recoverEnergy(st *groupState, p ruleConfig, now time.Time) {
	elapsedMin := (now.Unix() - st.EnergyUpdatedAt) / 60
	if elapsedMin <= 0 {
		return
	}
	gain := int(elapsedMin) * p.energyRecover
	if st.Energy+gain >= p.energyMax {
		st.Energy = p.energyMax
		st.EnergyUpdatedAt = now.Unix()
		return
	}
	st.Energy += gain
	// 仅前进整分钟，保留子分钟余数防漂移
	st.EnergyUpdatedAt += elapsedMin * 60
}
