package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler/web/dto/request"
	"plumebot/internal/handler/web/dto/response"
	"plumebot/pkg/version"
)

// SystemHandler 处理系统版本查询、在线更新与重启请求。
type SystemHandler struct {
	svc domain.UpdateService
}

func newSystemHandler(svc domain.UpdateService) *SystemHandler {
	return &SystemHandler{svc: svc}
}

// RegisterRoutes 注册系统版本与更新路由。
func (h *SystemHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/system/version", h.version)
	g.GET("/system/releases", h.releases)
	g.POST("/system/update", h.startUpdate)
	g.GET("/system/update/status", h.status)
	g.POST("/system/restart", h.restart)
}

func (h *SystemHandler) version(c *gin.Context) {
	if h.svc == nil {
		cur := version.Current()
		ok(c, response.SystemVersion{
			Version:       cur.Version,
			Commit:        cur.Commit,
			BuildTime:     cur.BuildTime,
			OS:            cur.OS,
			Arch:          cur.Arch,
			UpdateEnabled: false,
			CanUpdate:     false,
			UseProxy:      true,
			DisableReason: "更新服务未注入",
		})
		return
	}
	vi := h.svc.VersionInfo()
	ok(c, response.SystemVersion{
		Version:       vi.Version,
		Commit:        vi.Commit,
		BuildTime:     vi.BuildTime,
		OS:            vi.OS,
		Arch:          vi.Arch,
		UpdateEnabled: vi.UpdateEnabled,
		CanUpdate:     vi.CanUpdate,
		UseProxy:      vi.UseProxy,
		DisableReason: vi.DisableReason,
	})
}

func (h *SystemHandler) releases(c *gin.Context) {
	refresh := false
	if raw := strings.TrimSpace(c.Query("refresh")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			fail(c, http.StatusBadRequest, response.CodeBadRequest, "refresh 参数非法（仅支持 true/false）")
			return
		}
		refresh = parsed
	}
	ctx := c.Request.Context()
	if raw := strings.TrimSpace(c.Query("use_proxy")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			fail(c, http.StatusBadRequest, response.CodeBadRequest, "use_proxy 参数非法（仅支持 true/false）")
			return
		}
		ctx = domain.WithUpdateProxy(ctx, parsed)
	}
	if h.svc == nil {
		handleError(c, entity.ErrUpdateDisabled)
		return
	}
	res, err := h.svc.CheckReleases(ctx, refresh)
	if err != nil {
		handleError(c, err)
		return
	}
	items := make([]response.ReleaseItem, 0, len(res.Items))
	for _, it := range res.Items {
		items = append(items, response.ReleaseItem{
			Tag:         it.Tag,
			Name:        it.Name,
			PublishedAt: formatOptionalTime(it.PublishedAt),
			Prerelease:  it.Prerelease,
			Body:        it.Body,
			AssetName:   it.AssetName,
			AssetSize:   it.AssetSize,
		})
	}
	ok(c, response.ReleaseList{
		CurrentVersion: res.CurrentVersion,
		LatestVersion:  res.LatestVersion,
		HasUpdate:      res.HasUpdate,
		UseProxy:       res.UseProxy,
		CheckedAt:      formatOptionalTime(res.CheckedAt),
		Source:         res.Source,
		Items:          items,
	})
}

func (h *SystemHandler) startUpdate(c *gin.Context) {
	var req request.TriggerUpdate
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	if h.svc == nil {
		handleError(c, entity.ErrUpdateDisabled)
		return
	}
	ctx := c.Request.Context()
	if req.UseProxy != nil {
		ctx = domain.WithUpdateProxy(ctx, *req.UseProxy)
	}
	st, err := h.svc.StartUpdate(ctx, c.GetString(ctxKeyUsername), req.Tag)
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toUpdateStatusDTO(st))
}

func (h *SystemHandler) status(c *gin.Context) {
	if h.svc == nil {
		ok(c, response.UpdateStatus{Stage: string(entity.UpdateStageIdle)})
		return
	}
	ok(c, toUpdateStatusDTO(h.svc.Status()))
}

func (h *SystemHandler) restart(c *gin.Context) {
	if c.Request.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
		if err != nil {
			fail(c, http.StatusBadRequest, response.CodeBadRequest, "读取请求体失败")
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			var body map[string]any
			if err := json.Unmarshal(raw, &body); err != nil {
				fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
				return
			}
		}
	}
	if h.svc == nil {
		handleError(c, entity.ErrUpdateDisabled)
		return
	}
	if err := h.svc.RequestRestart(c.Request.Context(), c.GetString(ctxKeyUsername)); err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.SystemRestart{
		Restarting: true,
		Message:    "服务正在优雅重启...",
	})
}

func toUpdateStatusDTO(st entity.UpdateStatus) response.UpdateStatus {
	return response.UpdateStatus{
		Stage:           string(st.Stage),
		TargetTag:       st.TargetTag,
		UseProxy:        st.UseProxy,
		DownloadedBytes: st.DownloadedBytes,
		TotalBytes:      st.TotalBytes,
		ProgressPercent: st.ProgressPercent,
		Message:         st.Message,
		Error:           st.Error,
		StartedAt:       formatOptionalTime(st.StartedAt),
		UpdatedAt:       formatOptionalTime(st.UpdatedAt),
	}
}

func formatOptionalTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
