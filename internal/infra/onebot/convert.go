package onebot

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"

	zero "github.com/wdvxdr1123/ZeroBot"
	"github.com/wdvxdr1123/ZeroBot/message"
	"go.uber.org/zap"

	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/imagecache"
	"plumebot/pkg/base64util"
	"plumebot/pkg/logger"
)

var fileHashMissingWarned atomic.Bool

func toMessage(ev *zero.Event, cache *imagecache.Cache) (entity.Message, bool) {
	if ev.PostType != "message" {
		return entity.Message{}, false
	}
	if ev.MessageType != "group" && ev.MessageType != "private" {
		return entity.Message{}, false
	}
	return entity.Message{
		MessageID:   formatID(ev.MessageID),
		GroupID:     formatID(ev.GroupID),
		UserID:      formatID(ev.UserID),
		SenderName:  senderDisplayName(ev.Sender),
		Parts:       toParts(ev.Message, cache),
		Timestamp:   ev.Time,
		MessageType: ev.MessageType,
		Mentioned:   ev.IsToMe,
	}, true
}

func senderDisplayName(u *zero.User) string {
	if u == nil {
		return ""
	}
	if u.Card != "" {
		return u.Card
	}
	if u.NickName != "" {
		return u.NickName
	}
	return ""
}

func toParts(ev message.Message, cache *imagecache.Cache) []entity.ContentPart {
	parts := make([]entity.ContentPart, 0, len(ev))
	for _, seg := range ev {
		switch seg.Type {
		case "text":
			parts = append(parts, entity.ContentPart{Type: entity.PartTypeText, Text: seg.Data["text"]})
		case "at":
			qq := seg.Data["qq"]
			label := "[@" + qq + "]"
			if qq == "all" {
				label = "[@全体]"
			}
			parts = append(parts, entity.ContentPart{Type: entity.PartTypeAt, Text: label})
		case "image":
			p := entity.ContentPart{Type: entity.PartTypeImage, URL: seg.Data["url"]}
			if file := seg.Data["file"]; strings.HasPrefix(file, "base64://") {
				if data, err := decodeBase64File(file); err == nil {
					p.FileHash = md5Hex(data)
					if p.URL == "" && cache != nil {
						if path, err := cache.Save(data); err == nil {
							p.URL = path
						}
					}
				}
			} else {
				if h := normalizeFileHash(seg.Data["file"]); h != "" {
					p.FileHash = h
				} else if h := normalizeFileHash(seg.Data["file_md5"]); h != "" {
					p.FileHash = h
				}
			}
			if p.FileHash == "" {
				fields := []zap.Field{
					logger.S("url", p.URL),
					logger.S("file_field", seg.Data["file"]),
					logger.S("file_md5_field", seg.Data["file_md5"]),
				}
				if fileHashMissingWarned.CompareAndSwap(false, true) {
					logger.Warn("图片段无 FileHash（NapCat 未给 32hex 内容 md5），描述缓存将由拉取字节补算", fields...)
				} else {
					logger.Debug("图片段无 FileHash（描述缓存将由拉取字节补算）", fields...)
				}
			} else {
				logger.Debug("图片段 FileHash",
					logger.S("file_hash", p.FileHash), logger.S("url", p.URL))
			}
			parts = append(parts, p)
		case "record":
			parts = append(parts, entity.ContentPart{Type: entity.PartTypeAudio, URL: seg.Data["url"]})
		case "video":
			parts = append(parts, entity.ContentPart{Type: entity.PartTypeVideo, URL: seg.Data["url"]})
		case "file":
			parts = append(parts, entity.ContentPart{Type: entity.PartTypeFile, URL: seg.Data["url"]})
		case "face":
			parts = append(parts, entity.ContentPart{Type: entity.PartTypeText, Text: seg.Data["id"]})
		default:
			parts = append(parts, entity.ContentPart{Type: entity.PartTypeText, Text: "未知内容"})
		}
	}
	return parts
}

func decodeBase64File(file string) ([]byte, error) {
	if !strings.HasPrefix(file, "base64://") {
		return nil, errors.New("非 base64:// 图片段")
	}
	data := strings.TrimPrefix(file, "base64://")
	// 用 PathUnescape 还原 %XX，保留 base64 中的 '+' 不被转为空格。
	if unescaped, err := url.PathUnescape(data); err == nil {
		data = unescaped
	}
	return base64util.Decode(data)
}

// normalizeFileHash 从 file/file_md5 字段提取 32 位小写 MD5，无法识别时返回空串。
func normalizeFileHash(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || strings.HasPrefix(v, "base64://") {
		return ""
	}
	if i := strings.LastIndexAny(v, "/\\"); i >= 0 {
		v = v[i+1:]
	}
	if i := strings.IndexByte(v, '.'); i >= 0 {
		v = v[:i]
	}
	if len(v) != 32 {
		return ""
	}
	b, err := hex.DecodeString(v)
	if err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

func md5Hex(data []byte) string {
	sum := md5.Sum(data)
	return hex.EncodeToString(sum[:])
}

func toEvent(ev *zero.Event) (entity.Event, bool) {
	var t entity.EventType
	switch ev.PostType {
	case "notice":
		t = entity.EventNotice
	case "request":
		t = entity.EventRequest
	case "meta_event":
		t = entity.EventMeta
	default:
		return entity.Event{}, false
	}
	return entity.Event{
		Type:      t,
		SubType:   ev.DetailType,
		GroupID:   formatID(ev.GroupID),
		UserID:    formatID(ev.UserID),
		Timestamp: ev.Time,
		RawJSON:   ev.RawEvent.Raw,
	}, true
}

func formatID(v any) string {
	switch id := v.(type) {
	case int64:
		if id == 0 {
			return ""
		}
		return strconv.FormatInt(id, 10)
	case string:
		return id
	default:
		return ""
	}
}
