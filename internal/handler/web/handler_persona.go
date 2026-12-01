package web

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler/web/dto/request"
	"plumebot/internal/handler/web/dto/response"
)

// PersonaHandler 处理人格模板查询与更新请求。
type PersonaHandler struct {
	svc domain.Admin
}

func newPersonaHandler(svc domain.Admin) *PersonaHandler {
	return &PersonaHandler{svc: svc}
}

// RegisterRoutes 注册人格模板管理路由。
func (h *PersonaHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/personas", h.list)
	g.GET("/personas/:agent", h.get)
	g.PUT("/personas/:agent", h.upsert)
}

func (h *PersonaHandler) list(c *gin.Context) {
	items, err := h.svc.ListPersonas(c.Request.Context())
	if err != nil {
		handleError(c, err)
		return
	}
	out := make([]response.Persona, 0, len(items))
	for _, it := range items {
		out = append(out, toPersonaDTO(it))
	}
	ok(c, response.Items[response.Persona]{Items: out})
}

func (h *PersonaHandler) get(c *gin.Context) {
	p, err := h.svc.GetPersonaByAgent(c.Request.Context(), c.Param("agent"))
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toPersonaDTO(*p))
}

func (h *PersonaHandler) upsert(c *gin.Context) {
	var req request.Persona
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	got, err := h.svc.UpsertPersona(c.Request.Context(), c.GetString(ctxKeyUsername),
		entity.Persona{Agent: c.Param("agent"), Name: req.Name, SystemPrompt: req.SystemPrompt})
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toPersonaDTO(*got))
}

func toPersonaDTO(p entity.Persona) response.Persona {
	return response.Persona{Agent: p.Agent, Name: p.Name, SystemPrompt: p.SystemPrompt}
}
