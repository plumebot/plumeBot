package web

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain/entity"
	"plumebot/internal/handler/web/dto/response"
	logsvc "plumebot/internal/service/log"
)

// LogHandler 处理日志浏览与条件筛选请求。
type LogHandler struct {
	svc *logsvc.Service
}

func newLogHandler(svc *logsvc.Service) *LogHandler {
	return &LogHandler{svc: svc}
}

// RegisterRoutes 注册日志查询路由。
func (h *LogHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/logs", h.list)
}

var logLevelParams = map[string]entity.LogLevel{
	string(entity.LogLevelDebug): entity.LogLevelDebug,
	string(entity.LogLevelInfo):  entity.LogLevelInfo,
	string(entity.LogLevelWarn):  entity.LogLevelWarn,
	string(entity.LogLevelError): entity.LogLevelError,
	string(entity.LogLevelFatal): entity.LogLevelFatal,
}

func (h *LogHandler) list(c *gin.Context) {
	q, err := parseLogQuery(c)
	if err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, err.Error())
		return
	}
	fp, err := h.svc.Fingerprint(c.Request.Context(), q)
	if err != nil {
		handleError(c, err)
		return
	}
	etag := `W/"` + fp + `"`
	if etagMatches(c.Request.Header.Values("If-None-Match"), etag) {
		setLogCacheHeaders(c, etag)
		c.Status(http.StatusNotModified)
		return
	}

	page, err := h.svc.Query(c.Request.Context(), q)
	if err != nil {
		handleError(c, err)
		return
	}
	setLogCacheHeaders(c, etag)
	ok(c, response.LogPage{Items: toLogEntryDTOs(page.Items), HasMore: page.HasMore})
}

func setLogCacheHeaders(c *gin.Context, etag string) {
	c.Header("Cache-Control", "private, no-cache")
	c.Header("Vary", "Authorization")
	c.Header("ETag", etag)
}

// 按弱比较规则检查多行 If-None-Match 是否命中目标 ETag。
func etagMatches(headers []string, target string) bool {
	targetOpaque := strings.TrimPrefix(target, "W/")
	for _, header := range headers {
		for _, part := range strings.Split(header, ",") {
			tag := strings.TrimSpace(part)
			if tag == "" {
				continue
			}
			if tag == "*" || strings.TrimPrefix(tag, "W/") == targetOpaque {
				return true
			}
		}
	}
	return false
}

func toLogEntryDTOs(items []entity.LogEntry) []response.LogEntry {
	out := make([]response.LogEntry, 0, len(items))
	for _, it := range items {
		out = append(out, response.LogEntry{
			TS: it.TS, Level: it.Level, Message: it.Message, TraceID: it.TraceID, Fields: it.Fields,
		})
	}
	return out
}

func parseLogQuery(c *gin.Context) (entity.LogQuery, error) {
	q := entity.LogQuery{TraceID: c.Query("trace_id")}

	if raw := strings.TrimSpace(c.Query("levels")); raw != "" {
		for _, s := range strings.Split(raw, ",") {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			lv, ok := logLevelParams[s]
			if !ok {
				return q, &paramError{"levels 取值非法（可选 debug/info/warn/error/fatal）：" + s}
			}
			q.Levels = append(q.Levels, lv)
		}
	}

	for name, dst := range map[string]**time.Time{"begin": &q.Begin, "end": &q.End} {
		raw := strings.TrimSpace(c.Query(name))
		if raw == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return q, &paramError{name + " 需为 RFC3339 时间（如 2026-09-21T10:00:00+08:00）"}
		}
		*dst = &t
	}
	if q.Begin != nil && q.End != nil && q.End.Before(*q.Begin) {
		return q, &paramError{"end 不能早于 begin"}
	}

	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return q, &paramError{"limit 需为非负整数"}
		}
		q.Limit = n
	}
	if raw := strings.TrimSpace(c.Query("offset")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return q, &paramError{"offset 需为非负整数"}
		}
		q.Offset = n
	}
	return q, nil
}

type paramError struct{ msg string }

func (e *paramError) Error() string { return e.msg }
