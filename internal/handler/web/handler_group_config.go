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

// GroupConfigHandler 处理单群静态配置请求。
type GroupConfigHandler struct {
	svc domain.Admin
}

func newGroupConfigHandler(svc domain.Admin) *GroupConfigHandler {
	return &GroupConfigHandler{svc: svc}
}

// RegisterRoutes 注册群配置管理路由。
func (h *GroupConfigHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/groups/configs", h.list)
	g.GET("/groups/:group_id/config", h.get)
	g.PUT("/groups/:group_id/config", h.upsert)
	g.DELETE("/groups/:group_id/config", h.delete)
}

func (h *GroupConfigHandler) list(c *gin.Context) {
	items, err := h.svc.ListGroupConfigs(c.Request.Context())
	if err != nil {
		handleError(c, err)
		return
	}
	out := make([]response.GroupConfig, 0, len(items))
	for _, it := range items {
		out = append(out, toGroupConfigDTO(it, true))
	}
	ok(c, response.Items[response.GroupConfig]{Items: out})
}

func toGroupConfigDTO(cfg entity.GroupConfig, configured bool) response.GroupConfig {
	return response.GroupConfig{
		GroupID: cfg.GroupID, Mode: cfg.Mode,
		EnergyMax: cfg.EnergyMax, EnergyCost: cfg.EnergyCost, EnergyRecover: cfg.EnergyRecover,
		EnergyThreshold: cfg.EnergyThreshold, CooldownSeconds: cfg.CooldownSeconds,
		ConsecutiveLimit: cfg.ConsecutiveLimit, RestSeconds: cfg.RestSeconds,
		QuietHoursStart: cfg.QuietHoursStart, QuietHoursEnd: cfg.QuietHoursEnd,
		ShortMessageChars: cfg.ShortMessageChars, GroupMgmtEnabled: cfg.GroupMgmtEnabled,
		Configured: configured,
	}
}

func (h *GroupConfigHandler) get(c *gin.Context) {
	cfg, err := h.svc.GetGroupConfig(c.Request.Context(), c.Param("group_id"))
	if err != nil {
		// 未配置群按约定返回 200 及 configured=false，而非 404。
		if errors.Is(err, entity.ErrNotFound) {
			ok(c, response.GroupConfig{Configured: false})
			return
		}
		handleError(c, err)
		return
	}
	ok(c, toGroupConfigDTO(*cfg, true))
}

func (h *GroupConfigHandler) upsert(c *gin.Context) {
	var req request.GroupConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	cfg := entity.GroupConfig{
		GroupID: c.Param("group_id"), Mode: req.Mode, EnergyMax: int(req.EnergyMax),
		EnergyCost: int(req.EnergyCost), EnergyRecover: int(req.EnergyRecover), EnergyThreshold: int(req.EnergyThreshold),
		CooldownSeconds: int(req.CooldownSeconds), ConsecutiveLimit: int(req.ConsecutiveLimit), RestSeconds: int(req.RestSeconds),
		QuietHoursStart: req.QuietHoursStart, QuietHoursEnd: req.QuietHoursEnd,
		ShortMessageChars: int(req.ShortMessageChars), GroupMgmtEnabled: int(req.GroupMgmtEnabled),
	}
	got, err := h.svc.UpsertGroupConfig(c.Request.Context(), c.GetString(ctxKeyUsername), cfg)
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toGroupConfigDTO(*got, true))
}

func (h *GroupConfigHandler) delete(c *gin.Context) {
	if err := h.svc.DeleteGroupConfig(c.Request.Context(), c.GetString(ctxKeyUsername), c.Param("group_id")); err != nil {
		handleError(c, err)
		return
	}
	ok(c, nil)
}
