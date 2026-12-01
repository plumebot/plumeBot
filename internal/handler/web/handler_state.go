package web

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler/web/dto/response"
)

// StateHandler 处理会话运行态只读查询。
type StateHandler struct {
	svc domain.Admin
}

func newStateHandler(svc domain.Admin) *StateHandler {
	return &StateHandler{svc: svc}
}

// RegisterRoutes 注册运行态查询路由。
func (h *StateHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/sessions/:session_key/state", h.get)
}

func (h *StateHandler) get(c *gin.Context) {
	key := c.Param("session_key")
	st, err := h.svc.GetBotState(c.Request.Context(), key)
	if err != nil {
		if errors.Is(err, entity.ErrNotFound) {
			fail(c, http.StatusNotFound, response.CodeNotFound, "该会话暂无运行态（键 "+key+"）")
			return
		}
		handleError(c, err)
		return
	}
	ok(c, response.BotState{GroupID: st.GroupID, State: json.RawMessage(st.State)})
}
