package web

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler/web/dto/request"
	"plumebot/internal/handler/web/dto/response"
)

// PlatformHandler 处理平台连接配置池、扫码连接与 Agent 绑定请求。
type PlatformHandler struct {
	svc domain.Admin
}

func newPlatformHandler(svc domain.Admin) *PlatformHandler {
	return &PlatformHandler{svc: svc}
}

// RegisterRoutes 注册平台配置、扫码连接与绑定管理路由。
func (h *PlatformHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/platforms/configs", h.listConfigs)
	g.POST("/platforms/configs", h.createConfig)
	g.GET("/platforms/configs/:name", h.getConfig)
	g.PUT("/platforms/configs/:name", h.updateConfig)
	g.DELETE("/platforms/configs/:name", h.deleteConfig)

	qrStartLimiter := newIPLimiter(authRateLimit, authBurst)
	g.POST("/platforms/configs/:name/qr/start", qrStartLimiter.middleware(), h.startConfigQR)
	g.POST("/platforms/qr/start", qrStartLimiter.middleware(), h.startCreateQR)
	g.GET("/platforms/qr/sessions/:session_id", h.pollQR)
	g.DELETE("/platforms/qr/sessions/:session_id", h.cancelQR)

	g.GET("/agent-platforms", h.listBindings)
	g.GET("/agent-platforms/:agent", h.getBinding)
	g.PUT("/agent-platforms/:agent", h.setBinding)
}

func (h *PlatformHandler) listConfigs(c *gin.Context) {
	res, err := h.svc.ListPlatformConfigs(c.Request.Context())
	if err != nil {
		handleError(c, err)
		return
	}
	out := make([]response.PlatformConfigView, 0, len(res.Items))
	for _, v := range res.Items {
		out = append(out, toPlatformConfigViewDTO(v))
	}
	supported := res.SupportedPlatforms
	if supported == nil {
		supported = []string{}
	}
	ok(c, response.PlatformConfigList{
		Items:              out,
		RuntimeConfig:      res.RuntimeConfig,
		RuntimePlatform:    res.RuntimePlatform,
		SupportedPlatforms: supported,
	})
}

func (h *PlatformHandler) getConfig(c *gin.Context) {
	view, err := h.svc.GetPlatformConfig(c.Request.Context(), c.Param("name"))
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toPlatformConfigViewDTO(*view))
}

func (h *PlatformHandler) createConfig(c *gin.Context) {
	var req request.PlatformConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	created, err := h.svc.CreatePlatformConfig(c.Request.Context(), c.GetString(ctxKeyUsername), toPlatformUpdateEntity(req.Name, req))
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toPlatformConfigViewDTO(*created))
}

func (h *PlatformHandler) updateConfig(c *gin.Context) {
	var req request.PlatformConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	pathName := c.Param("name")
	if bodyName := strings.TrimSpace(req.Name); bodyName != "" && bodyName != strings.TrimSpace(pathName) {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "路径配置名称与请求体不一致")
		return
	}
	res, err := h.svc.UpdatePlatformConfig(c.Request.Context(), c.GetString(ctxKeyUsername), toPlatformUpdateEntity(pathName, req))
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.PlatformConfigUpdateResult{
		Config:          toPlatformConfigViewDTO(res.Config),
		RestartRequired: res.RestartRequired,
	})
}

func (h *PlatformHandler) deleteConfig(c *gin.Context) {
	if err := h.svc.DeletePlatformConfig(c.Request.Context(), c.GetString(ctxKeyUsername), c.Param("name")); err != nil {
		handleError(c, err)
		return
	}
	ok(c, nil)
}

func (h *PlatformHandler) startConfigQR(c *gin.Context) {
	var req request.QRConnectStart
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
			return
		}
	}
	view, err := h.svc.StartQRConnect(c.Request.Context(), c.GetString(ctxKeyUsername), entity.QRConnectStartRequest{
		Mode:       "update",
		ConfigName: c.Param("name"),
		Sandbox:    req.Sandbox,
		WebUIURL:   req.WebUIURL,
		WebUIToken: req.WebUIToken,
	})
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toQRSessionViewDTO(*view))
}

func (h *PlatformHandler) startCreateQR(c *gin.Context) {
	var req request.QRConnectStart
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = "create"
	}
	view, err := h.svc.StartQRConnect(c.Request.Context(), c.GetString(ctxKeyUsername), entity.QRConnectStartRequest{
		Mode:        mode,
		ConfigName:  req.Name,
		DisplayName: req.DisplayName,
		Platform:    req.Platform,
		Sandbox:     req.Sandbox,
		WebUIURL:    req.WebUIURL,
		WebUIToken:  req.WebUIToken,
	})
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toQRSessionViewDTO(*view))
}

func (h *PlatformHandler) pollQR(c *gin.Context) {
	res, err := h.svc.PollQRConnect(c.Request.Context(), c.GetString(ctxKeyUsername), c.Param("session_id"))
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toQRSessionPollViewDTO(*res))
}

func (h *PlatformHandler) cancelQR(c *gin.Context) {
	if err := h.svc.CancelQRConnect(c.Request.Context(), c.Param("session_id")); err != nil {
		handleError(c, err)
		return
	}
	ok(c, nil)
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
	cfgReadiness := res.ConfigReadiness
	if cfgReadiness == nil {
		cfgReadiness = map[string]bool{}
	}
	ok(c, response.AgentPlatformList{
		Items:              items,
		SupportedPlatforms: supported,
		PlatformReadiness:  readiness,
		ConfigReadiness:    cfgReadiness,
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
	target := strings.TrimSpace(req.PlatformConfig)
	if target == "" {
		target = strings.TrimSpace(req.Platform)
	}
	res, err := h.svc.SetAgentPlatform(c.Request.Context(), c.GetString(ctxKeyUsername), c.Param("agent"), target)
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.AgentPlatformSetResult{
		Agent:                res.Binding.Agent,
		Platform:             res.Binding.Platform,
		ActivePlatform:       res.Binding.ActivePlatform,
		PlatformConfig:       res.Binding.PlatformConfig,
		ActivePlatformConfig: res.Binding.ActivePlatformConfig,
		UpdatedAt:            res.Binding.UpdatedAt,
		ClearedSchedules:     res.ClearedSchedules,
		RestartRequired:      res.RestartRequired,
	})
}

func toPlatformUpdateEntity(name string, req request.PlatformConfig) entity.PlatformConfigUpdate {
	return entity.PlatformConfigUpdate{
		Name:              name,
		DisplayName:       req.DisplayName,
		Platform:          req.Platform,
		SelfID:            req.SelfID,
		WsURL:             req.WsURL,
		AccessToken:       req.AccessToken,
		ClearAccessToken:  req.ClearAccessToken,
		WebUIURL:          req.WebUIURL,
		WebUIToken:        req.WebUIToken,
		ClearWebUIToken:   req.ClearWebUIToken,
		AppID:             req.AppID,
		ClientSecret:      req.ClientSecret,
		ClearClientSecret: req.ClearClientSecret,
		Sandbox:           req.Sandbox,
	}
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
	boundAgents := v.BoundAgents
	if boundAgents == nil {
		boundAgents = []string{}
	}
	dto := response.PlatformConfigView{
		Name:          v.Name,
		DisplayName:   v.DisplayName,
		Platform:      v.Platform,
		Ready:         v.Ready,
		IsRunning:     v.IsRunning,
		BoundAgents:   boundAgents,
		MissingFields: missing,
		EnvOverridden: envOverridden,
		CreatedAt:     v.CreatedAt,
		UpdatedAt:     v.UpdatedAt,
	}
	if v.OneBot != nil {
		dto.OneBot = &response.OneBotConfigView{
			SelfID:            v.OneBot.SelfID,
			WsURL:             v.OneBot.WsURL,
			AccessTokenSet:    v.OneBot.AccessTokenSet,
			AccessTokenMasked: v.OneBot.AccessTokenMasked,
			WebUIURL:          v.OneBot.WebUIURL,
			WebUITokenSet:     v.OneBot.WebUITokenSet,
			WebUITokenMasked:  v.OneBot.WebUITokenMasked,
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
		Agent:                ap.Agent,
		Platform:             ap.Platform,
		ActivePlatform:       ap.ActivePlatform,
		PlatformConfig:       ap.PlatformConfig,
		ActivePlatformConfig: ap.ActivePlatformConfig,
		UpdatedAt:            ap.UpdatedAt,
	}
}

func toQRSessionViewDTO(v entity.QRSessionView) response.QRSessionView {
	return response.QRSessionView{
		SessionID:  v.SessionID,
		Platform:   v.Platform,
		ConfigName: v.ConfigName,
		Mode:       v.Mode,
		Status:     string(v.Status),
		Message:    v.Message,
		QRImage:    v.QRImage,
		QRURL:      v.QRURL,
		ExpiresAt:  v.ExpiresAt,
	}
}

func toQRSessionPollViewDTO(v entity.QRSessionPollView) response.QRSessionPollView {
	var cfgDTO *response.PlatformConfigView
	if v.Config != nil {
		c := toPlatformConfigViewDTO(*v.Config)
		cfgDTO = &c
	}
	return response.QRSessionPollView{
		SessionID:       v.SessionID,
		Platform:        v.Platform,
		ConfigName:      v.ConfigName,
		Status:          string(v.Status),
		Message:         v.Message,
		ExpiresAt:       v.ExpiresAt,
		AccountHint:     v.AccountHint,
		Config:          cfgDTO,
		RestartRequired: v.RestartRequired,
	}
}
