package web

// LLMHandler 管理 LLM 模型端点池与全局 LLM/向量设置路由（P10-002）。

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler/web/dto/request"
	"plumebot/internal/handler/web/dto/response"
)

// LLMHandler LLM 模型池与全局设置 handler 集。
type LLMHandler struct {
	svc domain.Admin
}

func newLLMHandler(svc domain.Admin) *LLMHandler {
	return &LLMHandler{svc: svc}
}

// RegisterRoutes 挂载 LLM 管理路由（挂载到已鉴权路由组）。
func (h *LLMHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/llm/models", h.listModels)
	g.POST("/llm/models", h.createModel)
	g.PUT("/llm/models/:name", h.updateModel)
	g.DELETE("/llm/models/:name", h.deleteModel)

	g.GET("/llm/settings", h.getSettings)
	g.PUT("/llm/settings", h.updateSettings)
}

func (h *LLMHandler) listModels(c *gin.Context) {
	items, err := h.svc.ListLLMModels(c.Request.Context())
	if err != nil {
		handleError(c, err)
		return
	}
	out := make([]response.LLMModelView, 0, len(items))
	for _, it := range items {
		out = append(out, toLLMModelViewDTO(it))
	}
	ok(c, response.Items[response.LLMModelView]{Items: out})
}

func (h *LLMHandler) createModel(c *gin.Context) {
	var req request.CreateLLMModel
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	created, err := h.svc.CreateLLMModel(c.Request.Context(), c.GetString(ctxKeyUsername), entity.LLMModel{
		Name:        req.Name,
		Provider:    req.Provider,
		BaseURL:     req.BaseURL,
		APIKey:      req.APIKey,
		Model:       req.Model,
		Temperature: req.Temperature,
		MaxTokens:   req.MaxTokens,
	})
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toLLMModelViewDTO(*created))
}

func (h *LLMHandler) updateModel(c *gin.Context) {
	var req request.UpdateLLMModel
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	pathName := c.Param("name")
	if bodyName := strings.TrimSpace(req.Name); bodyName != "" && bodyName != strings.TrimSpace(pathName) {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "路径模型名称与请求体不一致")
		return
	}
	res, err := h.svc.UpdateLLMModel(c.Request.Context(), c.GetString(ctxKeyUsername), entity.LLMModelUpdate{
		Name:        pathName,
		Provider:    req.Provider,
		BaseURL:     req.BaseURL,
		APIKey:      req.APIKey,
		ClearAPIKey: req.ClearAPIKey,
		Model:       req.Model,
		Temperature: req.Temperature,
		MaxTokens:   req.MaxTokens,
	})
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.LLMModelUpdateResult{
		Model:           toLLMModelViewDTO(res.Model),
		Reloaded:        res.Reloaded,
		RestartRequired: res.RestartRequired,
	})
}

func (h *LLMHandler) deleteModel(c *gin.Context) {
	if err := h.svc.DeleteLLMModel(c.Request.Context(), c.GetString(ctxKeyUsername), c.Param("name")); err != nil {
		handleError(c, err)
		return
	}
	ok(c, nil)
}

func (h *LLMHandler) getSettings(c *gin.Context) {
	st, err := h.svc.GetLLMSettings(c.Request.Context())
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toLLMSettingsViewDTO(*st))
}

func (h *LLMHandler) updateSettings(c *gin.Context) {
	var req request.LLMSettings
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	res, err := h.svc.UpdateLLMSettings(c.Request.Context(), c.GetString(ctxKeyUsername), entity.LLMSettingsUpdate{
		TimeoutSeconds:      req.TimeoutSeconds,
		EmbeddingModel:      req.EmbeddingModel,
		RecallMinSimilarity: req.RecallMinSimilarity,
	})
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.LLMSettingsUpdateResult{
		Settings:        toLLMSettingsViewDTO(res.Settings),
		Reloaded:        res.Reloaded,
		RestartRequired: res.RestartRequired,
	})
}

func toLLMModelViewDTO(v entity.LLMModelView) response.LLMModelView {
	return response.LLMModelView{
		Name:          v.Name,
		Provider:      v.Provider,
		BaseURL:       v.BaseURL,
		Model:         v.Model,
		APIKeySet:     v.APIKeySet,
		APIKeyMasked:  v.APIKeyMasked,
		EnvOverridden: v.EnvOverridden,
		Temperature:   v.Temperature,
		MaxTokens:     v.MaxTokens,
		UpdatedAt:     v.UpdatedAt,
	}
}

func toLLMSettingsViewDTO(v entity.LLMSettingsView) response.LLMSettingsView {
	tools := make([]response.AvailableTool, 0, len(v.AvailableTools))
	for _, t := range v.AvailableTools {
		tools = append(tools, response.AvailableTool{
			Name:        t.Name,
			Description: t.Description,
		})
	}
	return response.LLMSettingsView{
		TimeoutSeconds:      v.TimeoutSeconds,
		EmbeddingModel:      v.EmbeddingModel,
		RecallMinSimilarity: v.RecallMinSimilarity,
		UpdatedAt:           v.UpdatedAt,
		AvailableTools:      tools,
	}
}
