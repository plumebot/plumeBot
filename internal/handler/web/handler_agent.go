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

// AgentHandler 处理智能体配置与激活切换请求。
type AgentHandler struct {
	svc domain.Admin
}

func newAgentHandler(svc domain.Admin) *AgentHandler {
	return &AgentHandler{svc: svc}
}

// RegisterRoutes 注册智能体管理路由。
func (h *AgentHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/agents", h.list)
	g.GET("/agents/:name", h.get)
	g.POST("/agents", h.create)
	g.PUT("/agents/:name", h.update)
	g.PUT("/agents/:name/activate", h.activate)
	g.DELETE("/agents/:name", h.delete)
}

func (h *AgentHandler) list(c *gin.Context) {
	res, err := h.svc.ListAgents(c.Request.Context())
	if err != nil {
		handleError(c, err)
		return
	}
	items := make([]response.AgentProfileView, 0, len(res.Items))
	for _, it := range res.Items {
		items = append(items, toAgentProfileViewDTO(it))
	}
	ok(c, response.AgentList{
		Items:                 items,
		ActiveAgent:           res.ActiveAgent,
		RuntimePlatform:       res.RuntimePlatform,
		RuntimePlatformConfig: res.RuntimePlatformConfig,
	})
}

func (h *AgentHandler) get(c *gin.Context) {
	got, err := h.svc.GetAgent(c.Request.Context(), c.Param("name"))
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toAgentProfileViewDTO(*got))
}

func (h *AgentHandler) create(c *gin.Context) {
	var req request.UpsertAgent
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	created, err := h.svc.CreateAgent(c.Request.Context(), c.GetString(ctxKeyUsername), toAgentEntity(req.Name, req))
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toAgentProfileViewDTO(*created))
}

func (h *AgentHandler) update(c *gin.Context) {
	var req request.UpsertAgent
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	pathName := c.Param("name")
	if bodyName := strings.TrimSpace(req.Name); bodyName != "" && bodyName != strings.TrimSpace(pathName) {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "路径 Agent 名称与请求体不一致")
		return
	}
	res, err := h.svc.UpdateAgent(c.Request.Context(), c.GetString(ctxKeyUsername), toAgentEntity(pathName, req))
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.AgentMutationResult{
		Agent:            toAgentProfileViewDTO(res.Agent),
		Reloaded:         res.Reloaded,
		ClearedSchedules: res.ClearedSchedules,
		RestartRequired:  res.RestartRequired,
	})
}

func (h *AgentHandler) activate(c *gin.Context) {
	res, err := h.svc.ActivateAgent(c.Request.Context(), c.GetString(ctxKeyUsername), c.Param("name"))
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.AgentMutationResult{
		Agent:            toAgentProfileViewDTO(res.Agent),
		Reloaded:         res.Reloaded,
		ClearedSchedules: res.ClearedSchedules,
		RestartRequired:  res.RestartRequired,
	})
}

func (h *AgentHandler) delete(c *gin.Context) {
	if err := h.svc.DeleteAgent(c.Request.Context(), c.GetString(ctxKeyUsername), c.Param("name")); err != nil {
		handleError(c, err)
		return
	}
	ok(c, nil)
}

func toAgentEntity(name string, req request.UpsertAgent) entity.AgentProfile {
	var prompt entity.AgentPromptConfig
	if req.Prompt != nil {
		prompt = entity.AgentPromptConfig{
			FactsPerMember:       req.Prompt.FactsPerMember,
			JargonCap:            req.Prompt.JargonCap,
			DescribeRecentRounds: req.Prompt.DescribeRecentRounds,
			DescribePerTurnCap:   req.Prompt.DescribePerTurnCap,
		}
	}
	return entity.AgentProfile{
		Name:           name,
		DisplayName:    req.DisplayName,
		Description:    req.Description,
		SystemPrompt:   req.SystemPrompt,
		Platform:       req.Platform,
		PlatformConfig: req.PlatformConfig,
		ChatModel:      req.ChatModel,
		VisionModel:    req.VisionModel,
		Temperature:    req.Temperature,
		MaxTokens:      req.MaxTokens,
		ToolsEnabled:   req.ToolsEnabled,
		Prompt:         prompt,
	}
}

func toAgentProfileViewDTO(v entity.AgentProfileView) response.AgentProfileView {
	tools := make([]string, len(v.ToolsEnabled))
	copy(tools, v.ToolsEnabled)
	return response.AgentProfileView{
		Name:                      v.Name,
		DisplayName:               v.DisplayName,
		Description:               v.Description,
		SystemPrompt:              v.SystemPrompt,
		IsActive:                  v.IsActive,
		Platform:                  v.Platform,
		ActivePlatform:            v.ActivePlatform,
		PlatformConfig:            v.PlatformConfig,
		PlatformConfigDisplayName: v.PlatformConfigDisplayName,
		ActivePlatformConfig:      v.ActivePlatformConfig,
		RestartPending:            v.RestartPending,
		ChatModel:                 v.ChatModel,
		VisionModel:               v.VisionModel,
		Temperature:               v.Temperature,
		MaxTokens:                 v.MaxTokens,
		ToolsEnabled:              tools,
		Prompt: response.AgentPromptConfig{
			FactsPerMember:       v.Prompt.FactsPerMember,
			JargonCap:            v.Prompt.JargonCap,
			DescribeRecentRounds: v.Prompt.DescribeRecentRounds,
			DescribePerTurnCap:   v.Prompt.DescribePerTurnCap,
		},
		CreatedAt: v.CreatedAt,
		UpdatedAt: v.UpdatedAt,
	}
}
