package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

const (
	CompressBatch             = WindowCap - CompressionKeep
	CompressCooldown          = 60 * time.Second
	defaultMaxCooldownEntries = 1024
	DefaultCloseDrainTimeout  = 10 * time.Second
)

type CompressorOption func(*Compressor)

func WithCompressorClock(nowFn func() time.Time) CompressorOption {
	return func(c *Compressor) {
		if nowFn != nil {
			c.now = nowFn
		}
	}
}

func WithCompressorDrainTimeout(d time.Duration) CompressorOption {
	return func(c *Compressor) {
		if d > 0 {
			c.drainTimeout = d
		}
	}
}

// Compressor 编排会话窗口的异步一级压缩与摘要二级融合。
type Compressor struct {
	window       domain.Memory
	summarizer   domain.Summarizer
	summaries    *SummaryStore
	now          func() time.Time
	drainTimeout time.Duration
	stopCtx      context.Context
	stopCancel   context.CancelFunc

	wg          sync.WaitGroup
	mu          sync.Mutex
	closed      bool
	inflight    map[string]bool
	lastAttempt map[string]time.Time
}

func NewCompressor(window domain.Memory, summarizer domain.Summarizer, summaries *SummaryStore, opts ...CompressorOption) *Compressor {
	stopCtx, stopCancel := context.WithCancel(context.Background())
	c := &Compressor{
		window:       window,
		summarizer:   summarizer,
		summaries:    summaries,
		now:          time.Now,
		drainTimeout: DefaultCloseDrainTimeout,
		stopCtx:      stopCtx,
		stopCancel:   stopCancel,
		inflight:     make(map[string]bool),
		lastAttempt:  make(map[string]time.Time),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// Trigger 异步触发指定会话的窗口压缩，压缩中或冷却期内跳过。
func (c *Compressor) Trigger(ctx context.Context, chatID string) {
	if c.summarizer == nil {
		return
	}
	now := c.now()
	c.mu.Lock()
	c.purgeExpiredCooldownsLocked(now)
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.inflight[chatID] {
		c.mu.Unlock()
		logger.Debug("跳过压缩：会话压缩中", logger.S("chat_id", chatID))
		return
	}
	if t, ok := c.lastAttempt[chatID]; ok && now.Sub(t) < CompressCooldown {
		c.mu.Unlock()
		logger.Debug("跳过压缩：失败冷却期", logger.S("chat_id", chatID))
		return
	}
	c.inflight[chatID] = true
	if c.summaries != nil {
		c.summaries.Pin(chatID)
	}
	c.wg.Add(1)
	c.mu.Unlock()

	go c.run(ctx, chatID)
}

func (c *Compressor) Wait() {
	c.wg.Wait()
}

// Close 停止接受新压缩并在默认超时内排空在途任务。
func (c *Compressor) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), c.drainTimeout)
	defer cancel()
	_ = c.CloseContext(ctx)
}

// CloseContext 停止接受新压缩并等待在途任务完成，超时则取消。
func (c *Compressor) CloseContext(ctx context.Context) error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()

	done := make(chan struct{})
	go func() {
		c.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		c.stopCancel()
		return nil
	case <-ctx.Done():
		c.stopCancel()
		<-done
		return ctx.Err()
	}
}

func (c *Compressor) CooldownCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.lastAttempt)
}

func (c *Compressor) run(ctx context.Context, chatID string) {
	defer c.wg.Done()
	defer func() {
		if c.summaries != nil {
			c.summaries.Unpin(chatID)
		}
		c.mu.Lock()
		delete(c.inflight, chatID)
		c.mu.Unlock()
	}()
	if ctx == nil {
		ctx = context.Background()
	}
	// 剥离上游取消信号，仅由 stopCtx 统一控制停机排空
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stopUnreg := context.AfterFunc(c.stopCtx, cancel)
	defer func() {
		stopUnreg()
		cancel()
	}()

	if err := c.compress(runCtx, chatID); err != nil {
		now := c.now()
		c.mu.Lock()
		c.purgeExpiredCooldownsLocked(now)
		c.evictOldestCooldownIfFullLocked(chatID)
		c.lastAttempt[chatID] = now
		c.mu.Unlock()
		logger.Warn("窗口压缩失败，进入冷却",
			logger.S("chat_id", chatID), logger.Err(err))
	}
}

func (c *Compressor) purgeExpiredCooldownsLocked(now time.Time) {
	for id, failedAt := range c.lastAttempt {
		if now.Sub(failedAt) >= CompressCooldown {
			delete(c.lastAttempt, id)
		}
	}
}

func (c *Compressor) evictOldestCooldownIfFullLocked(incomingID string) {
	if _, exists := c.lastAttempt[incomingID]; exists || len(c.lastAttempt) < defaultMaxCooldownEntries {
		return
	}
	var oldestID string
	var oldestTime time.Time
	first := true
	for id, t := range c.lastAttempt {
		if first || t.Before(oldestTime) {
			oldestID = id
			oldestTime = t
			first = false
		}
	}
	if !first {
		delete(c.lastAttempt, oldestID)
	}
}

func (c *Compressor) compress(ctx context.Context, chatID string) error {
	if c.summarizer == nil {
		return errors.New("未配置摘要器")
	}
	if c.summaries != nil {
		c.summaries.Pin(chatID)
		defer c.summaries.Unpin(chatID)
	}

	msgs, err := c.window.GetWindow(ctx, chatID)
	if err != nil {
		return err
	}
	batchEnd := len(msgs) - CompressionKeep
	if batchEnd > CompressBatch {
		batchEnd = CompressBatch
	}
	if batchEnd <= 0 {
		logger.Debug("窗口不足一个压缩批次，跳过", logger.S("chat_id", chatID))
		c.mu.Lock()
		delete(c.lastAttempt, chatID)
		c.mu.Unlock()
		return nil
	}
	if c.summaries != nil {
		// 调 LLM 前先确认历史摘要可加载，避免污染 nextSeq
		if err := c.summaries.EnsureLoaded(ctx, chatID); err != nil {
			return fmt.Errorf("加载历史摘要失败: %w", err)
		}
	}
	batch := msgs[:batchEnd]

	text, err := c.summarizer.Summarize(ctx, systemSummaryPrompt, buildLevel1UserPrompt(batch))
	if err != nil {
		return fmt.Errorf("一级压缩失败: %w", err)
	}
	sum := parseSummary(text)
	sum.EventFrom, sum.EventTo = messageEventRange(batch)

	c.summaries.Append(ctx, chatID, sum.Text, sum.Keywords, sum.Decisions, sum.EventFrom, sum.EventTo)
	c.maybeFuse(ctx, chatID)

	ids := make([]string, len(batch))
	for i, m := range batch {
		ids[i] = m.MessageID
	}
	if _, err := c.window.RemoveByIDs(ctx, chatID, ids); err != nil {
		return fmt.Errorf("裁剪窗口失败: %w", err)
	}

	c.mu.Lock()
	delete(c.lastAttempt, chatID)
	c.mu.Unlock()

	logger.Info("窗口压缩完成",
		logger.S("chat_id", chatID),
		logger.I("batch", len(batch)),
		logger.I("summary_chars", len(sum.Text)))
	return nil
}

func (c *Compressor) maybeFuse(ctx context.Context, chatID string) {
	chain := c.summaries.GetAll(ctx, chatID)
	if len(chain) <= SummaryCap {
		return
	}
	fused, err := c.fuseSummaries(ctx, chain)
	if err != nil {
		logger.Warn("二级融合失败，FIFO 淘汰最旧摘要",
			logger.S("chat_id", chatID), logger.I64("count", int64(len(chain))), logger.Err(err))
		c.summaries.EvictOldest(ctx, chatID)
		return
	}
	c.summaries.ReplaceWithFused(ctx, chatID, fused.Text, fused.Keywords, fused.Decisions, fused.EventFrom, fused.EventTo)
}

func (c *Compressor) fuseSummaries(ctx context.Context, chain []entity.Summary) (entity.Summary, error) {
	text, err := c.summarizer.Summarize(ctx, systemFusePrompt, buildLevel2UserPrompt(chain))
	if err != nil {
		return entity.Summary{}, fmt.Errorf("二级融合失败: %w", err)
	}
	sum := parseSummary(text)
	sum.EventFrom, sum.EventTo = summaryEventRange(chain)
	return sum, nil
}

func summaryEventRange(chain []entity.Summary) (*int64, *int64) {
	if len(chain) == 0 {
		return nil, nil
	}
	var earliest, latest int64
	for i, sum := range chain {
		if sum.EventFrom == nil || sum.EventTo == nil {
			return nil, nil
		}
		if i == 0 || *sum.EventFrom < earliest {
			earliest = *sum.EventFrom
		}
		if i == 0 || *sum.EventTo > latest {
			latest = *sum.EventTo
		}
	}
	return &earliest, &latest
}

func messageEventRange(messages []entity.Message) (*int64, *int64) {
	if len(messages) == 0 {
		return nil, nil
	}
	var earliest, latest int64
	for i, msg := range messages {
		if msg.Timestamp <= 0 {
			return nil, nil
		}
		if i == 0 || msg.Timestamp < earliest {
			earliest = msg.Timestamp
		}
		if i == 0 || msg.Timestamp > latest {
			latest = msg.Timestamp
		}
	}
	return &earliest, &latest
}

type summaryJSON struct {
	Summary   string   `json:"summary"`
	Keywords  []string `json:"keywords"`
	Decisions []string `json:"decisions"`
}

func parseSummary(out string) entity.Summary {
	var j summaryJSON
	if err := json.Unmarshal([]byte(out), &j); err == nil && strings.TrimSpace(j.Summary) != "" {
		return entity.Summary{Text: strings.TrimSpace(j.Summary), Keywords: j.Keywords, Decisions: j.Decisions}
	}
	return entity.Summary{Text: strings.TrimSpace(out)}
}

const systemSummaryPrompt = `你是 QQ 群聊记录的摘要助手。你的任务是把一段群聊记录压缩成结构化摘要，保留话题脉络、关键事件与重要信息，丢弃闲聊与寒暄噪音。

输出严格为单个 JSON 对象，不要输出任何其他内容，格式如下：
{"summary":"不超过 150 字的中文摘要","keywords":["3 到 5 个话题关键词"],"decisions":["群聊中做出的关键决定或重要共识；没有则留空数组"]}`

const systemFusePrompt = `你是群聊长期记忆的融合助手。你会收到多条按时间排序的历史摘要，请把它们融合成一条更全面的综合摘要：去重、保留每条的关键信息、按时间脉络组织。

输出严格为单个 JSON 对象，不要输出任何其他内容，格式如下：
{"summary":"不超过 200 字的中文综合摘要","keywords":["3 到 5 个关键词"],"decisions":["关键决定或重要共识；没有则留空数组"]}`

func buildLevel1UserPrompt(batch []entity.Message) string {
	var sb strings.Builder
	sb.WriteString("以下是群聊记录（按时间顺序，每条为「发送者QQ号 + 内容」）：\n")
	for i, m := range batch {
		fmt.Fprintf(&sb, "%d [%s]: %s\n", i+1, m.UserID, m.ForLLM())
	}
	return sb.String()
}

func buildLevel2UserPrompt(chain []entity.Summary) string {
	var sb strings.Builder
	sb.WriteString("以下是若干条历史摘要（按时间顺序）：\n")
	for i, s := range chain {
		fmt.Fprintf(&sb, "[%d] %s\n", i+1, s.Text)
	}
	sb.WriteString("\n请融合为一条综合摘要。")
	return sb.String()
}
