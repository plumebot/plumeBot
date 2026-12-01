package ai

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"go.uber.org/zap"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/base64util"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
	"plumebot/pkg/ttlcache"
)

const (
	systemDescribePrompt = "你是图片描述助手。请用简体中文简洁描述图片内容，突出关键对象、场景与动作。"
	userDescribePrompt   = "请描述这张图片的内容。"
)

const (
	fetchTimeout        = 30 * time.Second
	maxImageBytes       = 10 << 20 // 10 MiB
	maxDescCacheEntries = 2000
	descRetryAfter      = 60 * time.Second
)

// EinoMediaDescriber 使用视觉模型生成图片文本描述，并维护成功缓存与失败冷却。
type EinoMediaDescriber struct {
	cm       model.BaseChatModel
	model    string
	http     *http.Client
	mu       sync.Mutex
	cache    *ttlcache.Cache[string, string]
	fails    map[string]time.Time
	cacheCap int
	nowFn    func() time.Time
}

// NewMediaDescriber 根据视觉模型配置构建图片描述器。
func NewMediaDescriber(ctx context.Context, cfg config.Config) (domain.MediaDescriber, error) {
	entry, ok := cfg.LLM.VisionEntry()
	if !ok {
		return nil, errors.New("llm.vision_model 未指向任何 models 条目（配置视觉模型条目后开启描述能力）")
	}
	cm, err := buildModelFromEntry(ctx, entry, cfg.LLM.TimeoutSeconds)
	if err != nil {
		return nil, err
	}
	return &EinoMediaDescriber{
		cm:    cm,
		model: entry.Model,
		http:  &http.Client{Timeout: fetchTimeout},
		cache: ttlcache.New[string, string](ttlcache.Options[string, string]{
			MaxEntries: maxDescCacheEntries,
		}),
		fails: make(map[string]time.Time),
	}, nil
}

// Describe 生成图片文本描述，命中缓存或失败冷却时直接返回。
func (d *EinoMediaDescriber) Describe(ctx context.Context, part entity.ContentPart) (string, error) {
	l := logger.From(ctx)
	key := imageContentKey(part)
	origin := keyOrigin(part)

	l.Debug("图片描述请求",
		logger.S("key", key),
		logger.S("key_origin", origin),
		logger.S("file_hash", fileHashPrefix(part.FileHash)),
		logger.S("url", part.URL),
		logger.B("has_base64", part.Base64 != ""))

	hitOrCooled := func(k, org string) (string, error, bool) {
		desc, okDesc, cooled := d.lookupDesc(k)
		if okDesc {
			l.Debug("图片描述缓存命中", logger.S("key", k), logger.S("key_origin", org))
			return desc, nil, true
		}
		if cooled {
			l.Debug("图片描述命中失败冷却",
				logger.S("key", k), logger.S("retry_after", descRetryAfter.String()))
			return "", fmt.Errorf("图片描述处于失败冷却期（%s 后重试）: %s", descRetryAfter, k), true
		}
		return "", nil, false
	}
	if desc, err, handled := hitOrCooled(key, origin); handled {
		return desc, err
	}

	// 无 FileHash 的远程图先本地拉取算 MD5，避免带时效签名的 URL 导致缓存不命中。
	initialKey := key
	var preload []byte
	var preMIME string
	if part.FileHash == "" && isRemoteURL(part) {
		data, mime, err := loadImageBytes(ctx, d.http, part)
		if err != nil {
			l.Debug("图片描述 URL 预拉取失败，缓存键保持 URL 兜底",
				logger.S("key", key), logger.Err(err))
		} else {
			preload, preMIME = data, mime
			key = "md5:" + md5Hex(data)
			origin = "fetched_md5"
			l.Debug("图片描述无 FileHash，已按拉取字节计算内容 MD5 作缓存键",
				logger.S("key", key), logger.I("bytes", len(data)))
		}
	}
	if key != initialKey {
		if desc, err, handled := hitOrCooled(key, origin); handled {
			return desc, err
		}
	}
	l.Debug("图片描述缓存未命中，进入模型调用",
		logger.S("key", key), logger.S("key_origin", origin))

	start := time.Now()
	var msgs []*schema.Message
	var err error
	switch {
	case preload != nil:
		msgs, err = buildDescribeUserBase64(preload, preMIME)
	default:
		msgs, err = buildDescribeUser(ctx, d.http, part)
	}
	if err != nil {
		d.markFail(key)
		l.Warn("图片描述加载失败",
			logger.S("key", key), logger.I64("latency_ms", time.Since(start).Milliseconds()), logger.Err(err))
		return "", fmt.Errorf("加载图片失败: %w", err)
	}

	out, err := d.cm.Generate(ctx, describeInput(msgs))
	if err != nil && isRemoteURL(part) {
		// 远程 URL 直传失败时，回退本地拉取并转 base64 重试一次。
		if data, mime, ferr := loadImageBytes(ctx, d.http, part); ferr == nil {
			l.Debug("图片描述 URL 直传失败，回退本地拉取 base64 重试", logger.I("bytes", len(data)))
			var fb []*schema.Message
			if fb, err = buildDescribeUserBase64(data, mime); err == nil {
				out, err = d.cm.Generate(ctx, describeInput(fb))
			}
		} else {
			err = ferr
		}
	}

	fields := []zap.Field{
		logger.S("model", d.model),
		logger.I64("latency_ms", time.Since(start).Milliseconds()),
	}
	if err != nil {
		d.markFail(key)
		fields = append(fields,
			logger.S("key", key), logger.S("key_origin", origin), logger.Err(err))
		l.Warn("图片描述模型调用失败", fields...)
		return "", fmt.Errorf("视觉推理失败: %w", err)
	}
	if out.ResponseMeta != nil && out.ResponseMeta.Usage != nil {
		u := out.ResponseMeta.Usage
		fields = append(fields,
			logger.I("prompt_tokens", u.PromptTokens),
			logger.I("completion_tokens", u.CompletionTokens),
			logger.I("total_tokens", u.TotalTokens))
	}
	fields = append(fields, logger.S("key", key), logger.S("key_origin", origin))
	l.Info("模型调用", fields...)

	if key != "" && out.Content != "" {
		d.mu.Lock()
		d.ensureInitLocked()
		d.cache.Set(key, out.Content)
		delete(d.fails, key)
		cacheSize := d.cache.Len()
		d.mu.Unlock()
		l.Debug("图片描述已写入缓存",
			logger.S("key", key), logger.S("key_origin", origin), logger.I("cache_size", cacheSize))
	} else if key != "" && out.Content == "" {
		l.Warn("图片描述返回空内容，未缓存", logger.S("key", key), logger.S("key_origin", origin))
	}
	return out.Content, nil
}

func isRemoteURL(p entity.ContentPart) bool {
	return strings.HasPrefix(p.URL, "http://") || strings.HasPrefix(p.URL, "https://")
}

func buildDescribeUser(ctx context.Context, client *http.Client, part entity.ContentPart) ([]*schema.Message, error) {
	if isRemoteURL(part) {
		return ToSchema([]entity.ChatMessage{{
			Role: entity.RoleUser,
			Parts: []entity.ContentPart{
				{Type: entity.PartTypeText, Text: userDescribePrompt},
				{Type: entity.PartTypeImage, URL: part.URL},
			},
		}})
	}
	data, mime, err := loadImageBytes(ctx, client, part)
	if err != nil {
		return nil, err
	}
	return buildDescribeUserBase64(data, mime)
}

func buildDescribeUserBase64(data []byte, mime string) ([]*schema.Message, error) {
	b64 := base64.StdEncoding.EncodeToString(data)
	return ToSchema([]entity.ChatMessage{{
		Role: entity.RoleUser,
		Parts: []entity.ContentPart{
			{Type: entity.PartTypeText, Text: userDescribePrompt},
			{Type: entity.PartTypeImage, Base64: b64, MIMEType: mime},
		},
	}})
}

func describeInput(user []*schema.Message) []*schema.Message {
	return append([]*schema.Message{schema.SystemMessage(systemDescribePrompt)}, user...)
}

func (d *EinoMediaDescriber) now() time.Time {
	if d.nowFn != nil {
		return d.nowFn()
	}
	return time.Now()
}

func (d *EinoMediaDescriber) maxEntries() int {
	if d.cacheCap > 0 {
		return d.cacheCap
	}
	return maxDescCacheEntries
}

func (d *EinoMediaDescriber) ensureInitLocked() {
	if d.cache == nil {
		d.cache = ttlcache.New[string, string](ttlcache.Options[string, string]{
			MaxEntries: d.maxEntries(),
			Now:        d.nowFn,
		})
	}
	if d.fails == nil {
		d.fails = make(map[string]time.Time)
	}
}

func (d *EinoMediaDescriber) sweepExpiredFailsLocked(now time.Time) {
	for k, retryAt := range d.fails {
		if !now.Before(retryAt) {
			delete(d.fails, k)
		}
	}
}

func (d *EinoMediaDescriber) markFail(key string) {
	if key == "" {
		return
	}
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()
	d.sweepExpiredFailsLocked(now)
	if _, exists := d.fails[key]; !exists && len(d.fails) >= d.maxEntries() {
		return
	}
	d.fails[key] = now.Add(descRetryAfter)
}

func (d *EinoMediaDescriber) lookupDesc(key string) (string, bool, bool) {
	if key == "" {
		return "", false, false
	}
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureInitLocked()
	if desc, ok := d.cache.Get(key); ok {
		return desc, true, false
	}
	if retryAt, ok := d.fails[key]; ok {
		if now.Before(retryAt) {
			return "", false, true
		}
		delete(d.fails, key)
	}
	return "", false, false
}

func imageContentKey(p entity.ContentPart) string {
	hasSource := p.URL != "" || p.Base64 != ""
	// 仅在存在实际图片来源时使用 FileHash，避免空来源占位项误触冷却。
	if p.FileHash != "" && hasSource {
		return "md5:" + p.FileHash
	}
	if p.Base64 != "" {
		if data, err := base64util.Decode(p.Base64); err == nil {
			sum := md5.Sum(data)
			return "md5:" + hex.EncodeToString(sum[:])
		}
	}
	if p.URL != "" {
		return "url:" + p.URL
	}
	return ""
}

func md5Hex(data []byte) string {
	sum := md5.Sum(data)
	return hex.EncodeToString(sum[:])
}

func keyOrigin(p entity.ContentPart) string {
	if p.FileHash != "" && (p.URL != "" || p.Base64 != "") {
		return "file_hash"
	}
	if p.Base64 != "" {
		return "base64"
	}
	if p.URL != "" {
		return "url"
	}
	return "none"
}

func fileHashPrefix(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func loadImageBytes(ctx context.Context, client *http.Client, part entity.ContentPart) ([]byte, string, error) {
	var data []byte
	var err error

	switch {
	case part.Base64 != "":
		data, err = base64util.Decode(part.Base64)
		if err != nil {
			return nil, "", fmt.Errorf("解码 Base64 图片失败: %w", err)
		}
	case strings.HasPrefix(part.URL, "http://") || strings.HasPrefix(part.URL, "https://"):
		data, err = fetchImage(ctx, client, part.URL)
		if err != nil {
			return nil, "", err
		}
	case part.URL != "":
		data, err = os.ReadFile(part.URL)
		if err != nil {
			return nil, "", fmt.Errorf("读取本地图片 %s 失败: %w", part.URL, err)
		}
	default:
		return nil, "", errors.New("图片描述输入为空：URL 与 Base64 均为空")
	}

	mime := part.MIMEType
	if mime == "" {
		mime = http.DetectContentType(data)
	}
	return data, mime, nil
}

func fetchImage(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("构造图片请求失败: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("拉取图片 %s 失败: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("拉取图片 %s 失败: HTTP %d", url, resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取图片响应失败: %w", err)
	}
	if len(data) > maxImageBytes {
		return nil, fmt.Errorf("图片 %s 超过大小上限 %d 字节", url, maxImageBytes)
	}
	return data, nil
}
