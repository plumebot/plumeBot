package web

import (
	"github.com/gin-gonic/gin"

	"plumebot/internal/domain"
	"plumebot/internal/handler/web/dto/response"
)

// SessionHandler 处理活跃会话列表与窗口消息只读查询。
type SessionHandler struct {
	svc domain.Admin
}

func newSessionHandler(svc domain.Admin) *SessionHandler {
	return &SessionHandler{svc: svc}
}

// RegisterRoutes 注册会话窗口查询路由。
func (h *SessionHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/sessions", h.list)
	g.GET("/sessions/:session_key/window", h.window)
}

func (h *SessionHandler) list(c *gin.Context) {
	ovs := h.svc.ListSessions(c.Request.Context())
	items := make([]response.SessionOverview, 0, len(ovs))
	for _, o := range ovs {
		items = append(items, response.SessionOverview{
			Key: o.Key, DisplayName: o.DisplayName, Remark: o.Remark,
			Count: o.Count, LastTS: o.LastTS, LastRender: o.LastRender,
		})
	}
	ok(c, response.Items[response.SessionOverview]{Items: items})
}

func (h *SessionHandler) window(c *gin.Context) {
	ctx, key := c.Request.Context(), c.Param("session_key")
	msgs := h.svc.GetSessionWindow(ctx, key)
	items := make([]response.SessionMessage, 0, len(msgs))
	for _, m := range msgs {
		items = append(items, response.SessionMessage{
			MessageID: m.MessageID, Sender: m.Sender, SendAt: m.SendAt, Self: m.Self, Render: m.Render,
		})
	}
	sums := h.svc.GetSessionSummaries(ctx, key)
	summaries := make([]response.SessionSummary, 0, len(sums))
	for _, s := range sums {
		summaries = append(summaries, response.SessionSummary{
			Text: s.Text, Keywords: s.Keywords, Decisions: s.Decisions, CreatedAt: s.CreatedAt,
		})
	}
	ok(c, response.SessionWindow{Items: items, Summaries: summaries})
}
