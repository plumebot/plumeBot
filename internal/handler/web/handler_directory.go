package web

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler/web/dto/request"
	"plumebot/internal/handler/web/dto/response"
)

// DirectoryHandler 处理群聊与成员目录摘要查询及备注维护请求。
type DirectoryHandler struct {
	svc domain.Admin
}

func newDirectoryHandler(svc domain.Admin) *DirectoryHandler {
	return &DirectoryHandler{svc: svc}
}

// RegisterRoutes 注册群聊与成员目录管理路由。
func (h *DirectoryHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/groups/summary", h.listGroups)
	g.PUT("/groups/:group_id/remark", h.updateGroupRemark)
	g.GET("/member-facts/members", h.listFactMembers)
	g.PUT("/members/remark", h.updateMemberRemark)
	g.POST("/directory/sync", h.syncDirectoryName)
}

func (h *DirectoryHandler) listGroups(c *gin.Context) {
	res, err := h.svc.ListGroupSummaries(c.Request.Context(), c.Query("q"), c.Query("scope"))
	if err != nil {
		handleError(c, err)
		return
	}

	items := make([]response.GroupSummary, 0, len(res.Items))
	for _, it := range res.Items {
		items = append(items, response.GroupSummary{
			GroupID:          it.GroupID,
			Name:             it.Name,
			Remark:           it.Remark,
			Configured:       it.Configured,
			Mode:             it.Mode,
			EnergyMax:        it.EnergyMax,
			GroupMgmtEnabled: it.GroupMgmtEnabled,
			HasProfile:       it.HasProfile,
			ProfilePreview:   it.ProfilePreview,
			TopicsPreview:    it.TopicsPreview,
			JargonTotal:      it.JargonTotal,
			JargonPending:    it.JargonPending,
			FactMemberCount:  it.FactMemberCount,
			FactCount:        it.FactCount,
			HasBotState:      it.HasBotState,
			LastActiveAt:     it.LastActiveAt,
		})
	}

	privStates := make([]response.PrivateSessionState, 0, len(res.PrivateStateSessions))
	for _, st := range res.PrivateStateSessions {
		privStates = append(privStates, response.PrivateSessionState{
			SessionKey:   st.SessionKey,
			UserID:       st.UserID,
			DisplayName:  st.DisplayName,
			Remark:       st.Remark,
			LastActiveAt: st.LastActiveAt,
		})
	}

	privSessions := make([]response.PrivateSessionSummary, 0, len(res.PrivateSessions))
	for _, ps := range res.PrivateSessions {
		privSessions = append(privSessions, response.PrivateSessionSummary{
			SessionKey:   ps.SessionKey,
			UserID:       ps.UserID,
			DisplayName:  ps.DisplayName,
			Remark:       ps.Remark,
			HasBotState:  ps.HasBotState,
			LastActiveAt: ps.LastActiveAt,
		})
	}

	ok(c, response.GroupSummaryList{
		Items:                  items,
		Total:                  res.Total,
		PrivateFactMemberCount: res.PrivateFactMemberCount,
		PrivateFactCount:       res.PrivateFactCount,
		PrivateStateSessions:   privStates,
		PrivateSessions:        privSessions,
	})
}

func (h *DirectoryHandler) updateGroupRemark(c *gin.Context) {
	var req request.GroupRemark
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	got, err := h.svc.UpdateGroupRemark(c.Request.Context(), c.GetString(ctxKeyUsername), c.Param("group_id"), req.Remark)
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.ChatGroupMeta{
		GroupID:      got.GroupID,
		Name:         got.Name,
		Remark:       got.Remark,
		LastActiveAt: got.LastActiveAt,
		UpdatedAt:    got.UpdatedAt,
	})
}

func (h *DirectoryHandler) listFactMembers(c *gin.Context) {
	items, err := h.svc.ListFactMembers(c.Request.Context(), c.Query("group_id"), c.Query("q"))
	if err != nil {
		handleError(c, err)
		return
	}
	out := make([]response.FactMemberSummary, 0, len(items))
	for _, it := range items {
		out = append(out, response.FactMemberSummary{
			GroupID:      it.GroupID,
			UserID:       it.UserID,
			DisplayName:  it.DisplayName,
			Remark:       it.Remark,
			FactCount:    it.FactCount,
			FactPreview:  it.FactPreview,
			LastActiveAt: it.LastActiveAt,
		})
	}
	ok(c, response.Items[response.FactMemberSummary]{Items: out})
}

func (h *DirectoryHandler) updateMemberRemark(c *gin.Context) {
	var req request.MemberRemark
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	got, err := h.svc.UpdateMemberRemark(c.Request.Context(), c.GetString(ctxKeyUsername), req.GroupID, req.UserID, req.Remark)
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.ChatMemberMeta{
		GroupID:      got.GroupID,
		UserID:       got.UserID,
		DisplayName:  got.DisplayName,
		Remark:       got.Remark,
		LastActiveAt: got.LastActiveAt,
		UpdatedAt:    got.UpdatedAt,
	})
}

func (h *DirectoryHandler) syncDirectoryName(c *gin.Context) {
	var req request.DirectorySync
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	got, err := h.svc.SyncDirectoryName(c.Request.Context(), c.GetString(ctxKeyUsername), entity.DirectorySyncRequest{
		TargetType: req.TargetType,
		GroupID:    req.GroupID,
		UserID:     req.UserID,
	})
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.DirectorySyncResult{
		TargetType: got.TargetType,
		GroupID:    got.GroupID,
		UserID:     got.UserID,
		Name:       got.Name,
		Remark:     got.Remark,
		UpdatedAt:  got.UpdatedAt,
	})
}
