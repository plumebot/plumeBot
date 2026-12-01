package web

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain"
	"plumebot/internal/handler/web/dto/request"
	"plumebot/internal/handler/web/dto/response"
)

// MemberFactHandler 处理成员事实的查询、补记与删除请求。
type MemberFactHandler struct {
	svc domain.Admin
}

func newMemberFactHandler(svc domain.Admin) *MemberFactHandler {
	return &MemberFactHandler{svc: svc}
}

// RegisterRoutes 注册成员事实管理路由。
func (h *MemberFactHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/member-facts", h.list)
	g.POST("/member-facts", h.add)
	g.DELETE("/member-facts", h.delete)
}

func (h *MemberFactHandler) list(c *gin.Context) {
	items, err := h.svc.ListMemberFacts(c.Request.Context(), c.Query("group_id"), c.Query("user_id"))
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.Items[string]{Items: items})
}

func (h *MemberFactHandler) add(c *gin.Context) {
	var req request.MemberFact
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	if err := h.svc.AddMemberFact(c.Request.Context(), c.GetString(ctxKeyUsername), req.GroupID, req.UserID, req.Fact); err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.MemberFact{Fact: req.Fact})
}

func (h *MemberFactHandler) delete(c *gin.Context) {
	groupID, userID, fact := c.Query("group_id"), c.Query("user_id"), c.Query("fact")
	if err := h.svc.DeleteMemberFact(c.Request.Context(), c.GetString(ctxKeyUsername), groupID, userID, fact); err != nil {
		handleError(c, err)
		return
	}
	ok(c, nil)
}
