package web

// PlatformHandler 平台连接配置与 Agent 平台绑定管理域 handler（P9-005）。

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler/web/dto/request"
	"plumebot/internal/handler/web/dto/response"
)

// PlatformHandler 平台连接配置与绑定域 handler 集。
type PlatformHandler struct {
	svc domain.Admin
}

func newPlatformHandler(svc domain.Admin) *PlatformHandler {
	return &PlatformHandler{svc: svc}
}

// RegisterRoutes 挂载平台配置与 Agent 绑定路由（挂载到已鉴权路由组）。
func (h *PlatformHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/platforms/configs", h.listConfigs)
	g.GET("/platforms/configs/:platform", h.getConfig)
	g.PUT("/platforms/configs/:platform", h.updateConfig)

	g.GET("/agent-platforms", h.listBindings)
	g.GET("/agent-platforms/:agent", h.getBinding)
	g.PUT("/agent-platforms/:agent", h.setBinding)
}

func (h *PlatformHandler) listConfigs(c *gin.Context) {
	views, err := h.svc.ListPlatformConfigs(c.Request.Context())
	if err != nil {
		handleError(c, err)
		return
	}
	out := make([]response.PlatformConfigView, 0, len(views))
	for _, v := range views {
		out = append(out, toPlatformConfigViewDTO(v))
	}
	ok(c, response.Items[response.PlatformConfigView]{Items: out})
}

func (h *PlatformHandler) getConfig(c *gin.Context) {
	view, err := h.svc.GetPlatformConfig(c.Request.Context(), c.Param("platform"))
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toPlatformConfigViewDTO(*view))
}

func (h *PlatformHandler) updateConfig(c *gin.Context) {
	var req request.PlatformConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	res, err := h.svc.UpdatePlatformConfig(c.Request.Context(), c.GetString(ctxKeyUsername), entity.PlatformConfigUpdate{
		Platform:          c.Param("platform"),
		SelfID:            req.SelfID,
		WsURL:             req.WsURL,
		AccessToken:       req.AccessToken,
		ClearAccessToken:  req.ClearAccessToken,
		AppID:             req.AppID,
		ClientSecret:      req.ClientSecret,
		ClearClientSecret: req.ClearClientSecret,
		Sandbox:           req.Sandbox,
	})
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.PlatformConfigUpdateResult{
		Config:          toPlatformConfigViewDTO(res.Config),
		RestartRequired: res.RestartRequired,
	})
}

func (h *PlatformHandler) listBindings(c *gin.Context) {
	res, err := h.svc.ListAgentPlatforms(c.Request.Context())
	if err != nil {
		handleError(c, err)
		return
	}
	items := make([]response.AgentPlatform, 0, len(res.Items))
	for _, it := range res.Items {
		items = append(items, toAgentPlatformDTO(it))
	}
	supported := res.SupportedPlatforms
	if supported == nil {
		supported = []string{}
	}
	readiness := res.PlatformReadiness
	if readiness == nil {
		readiness = map[string]bool{}
	}
	ok(c, response.AgentPlatformList{
		Items:              items,
		SupportedPlatforms: supported,
		PlatformReadiness:  readiness,
	})
}

func (h *PlatformHandler) getBinding(c *gin.Context) {
	got, err := h.svc.GetAgentPlatform(c.Request.Context(), c.Param("agent"))
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toAgentPlatformDTO(*got))
}

func (h *PlatformHandler) setBinding(c *gin.Context) {
	var req request.AgentPlatform
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	res, err := h.svc.SetAgentPlatform(c.Request.Context(), c.GetString(ctxKeyUsername), c.Param("agent"), req.Platform)
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.AgentPlatformSetResult{
		Agent:            res.Binding.Agent,
		Platform:         res.Binding.Platform,
		ActivePlatform:   res.Binding.ActivePlatform,
		UpdatedAt:        res.Binding.UpdatedAt,
		ClearedSchedules: res.ClearedSchedules,
		RestartRequired:  res.RestartRequired,
	})
}

func toPlatformConfigViewDTO(v entity.PlatformConfigView) response.PlatformConfigView {
	missing := v.MissingFields
	if missing == nil {
		missing = []string{}
	}
	envOverridden := v.EnvOverridden
	if envOverridden == nil {
		envOverridden = map[string]bool{}
	}
	dto := response.PlatformConfigView{
		Platform:      v.Platform,
		Ready:         v.Ready,
		MissingFields: missing,
		EnvOverridden: envOverridden,
		UpdatedAt:     v.UpdatedAt,
	}
	if v.OneBot != nil {
		dto.OneBot = &response.OneBotConfigView{
			SelfID:            v.OneBot.SelfID,
			WsURL:             v.OneBot.WsURL,
			AccessTokenSet:    v.OneBot.AccessTokenSet,
			AccessTokenMasked: v.OneBot.AccessTokenMasked,
		}
	}
	if v.QQBot != nil {
		dto.QQBot = &response.QQBotConfigView{
			AppID:              v.QQBot.AppID,
			ClientSecretSet:    v.QQBot.ClientSecretSet,
			ClientSecretMasked: v.QQBot.ClientSecretMasked,
			Sandbox:            v.QQBot.Sandbox,
		}
	}
	return dto
}

func toAgentPlatformDTO(ap entity.AgentPlatform) response.AgentPlatform {
	return response.AgentPlatform{
		Agent:          ap.Agent,
		Platform:       ap.Platform,
		ActivePlatform: ap.ActivePlatform,
		UpdatedAt:      ap.UpdatedAt,
	}
}
