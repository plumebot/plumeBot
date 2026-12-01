package web

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain"
	"plumebot/internal/handler/web/dto/request"
	"plumebot/internal/handler/web/dto/response"
)

// JargonHandler 处理群黑话查询、增删与审核请求。
type JargonHandler struct {
	svc domain.Admin
}

func newJargonHandler(svc domain.Admin) *JargonHandler {
	return &JargonHandler{svc: svc}
}

// RegisterRoutes 注册群黑话管理路由。
func (h *JargonHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/groups/:group_id/jargons", h.list)
	g.POST("/groups/:group_id/jargons", h.add)
	g.DELETE("/groups/:group_id/jargons", h.delete)
	g.POST("/groups/:group_id/jargons/confirm", h.confirm)
}

func (h *JargonHandler) list(c *gin.Context) {
	items, err := h.svc.ListJargonWithStatus(c.Request.Context(), c.Param("group_id"), c.Query("status"))
	if err != nil {
		handleError(c, err)
		return
	}
	out := make([]response.Jargon, 0, len(items))
	for _, it := range items {
		out = append(out, response.Jargon{Jargon: it.Jargon, Status: it.Status})
	}
	ok(c, response.Items[response.Jargon]{Items: out})
}

func (h *JargonHandler) add(c *gin.Context) {
	var req request.Jargon
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	got, err := h.svc.AddJargon(c.Request.Context(), c.GetString(ctxKeyUsername), c.Param("group_id"), req.Jargon)
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.Jargon{Jargon: got.Jargon, Status: got.Status})
}

func (h *JargonHandler) delete(c *gin.Context) {
	var req request.Jargon
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	if err := h.svc.DeleteJargon(c.Request.Context(), c.GetString(ctxKeyUsername), c.Param("group_id"), req.Jargon); err != nil {
		handleError(c, err)
		return
	}
	ok(c, nil)
}

func (h *JargonHandler) confirm(c *gin.Context) {
	var req request.Jargon
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	got, err := h.svc.ConfirmJargon(c.Request.Context(), c.GetString(ctxKeyUsername), c.Param("group_id"), req.Jargon)
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.Jargon{Jargon: got.Jargon, Status: got.Status})
}
