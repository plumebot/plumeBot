package web

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler/web/dto/request"
	"plumebot/internal/handler/web/dto/response"
)

// GroupProfileHandler 处理群画像读写与删除请求。
type GroupProfileHandler struct {
	svc domain.Admin
}

func newGroupProfileHandler(svc domain.Admin) *GroupProfileHandler {
	return &GroupProfileHandler{svc: svc}
}

// RegisterRoutes 注册群画像管理路由。
func (h *GroupProfileHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/groups/:group_id/profile", h.get)
	g.PUT("/groups/:group_id/profile", h.upsert)
	g.DELETE("/groups/:group_id/profile", h.delete)
}

func (h *GroupProfileHandler) get(c *gin.Context) {
	p, err := h.svc.GetGroupProfile(c.Request.Context(), c.Param("group_id"))
	if err != nil {
		if errors.Is(err, entity.ErrNotFound) {
			ok(c, response.GroupProfile{Configured: false})
			return
		}
		handleError(c, err)
		return
	}
	ok(c, toProfileDTO(*p, true))
}

func (h *GroupProfileHandler) upsert(c *gin.Context) {
	var req request.GroupProfile
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	got, err := h.svc.UpsertGroupProfile(c.Request.Context(), c.GetString(ctxKeyUsername),
		entity.GroupProfile{
			GroupID: c.Param("group_id"), Culture: req.Culture, Topics: req.Topics,
			ActiveHours: req.ActiveHours, Rules: req.Rules, Atmosphere: req.Atmosphere,
		})
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toProfileDTO(*got, true))
}

func (h *GroupProfileHandler) delete(c *gin.Context) {
	if err := h.svc.DeleteGroupProfile(c.Request.Context(), c.GetString(ctxKeyUsername), c.Param("group_id")); err != nil {
		handleError(c, err)
		return
	}
	ok(c, nil)
}

func toProfileDTO(p entity.GroupProfile, configured bool) response.GroupProfile {
	return response.GroupProfile{
		Culture: p.Culture, Topics: p.Topics, ActiveHours: p.ActiveHours,
		Rules: p.Rules, Atmosphere: p.Atmosphere, Configured: configured,
	}
}
