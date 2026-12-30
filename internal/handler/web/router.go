package web

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain"
	logsvc "plumebot/internal/service/log"
	"plumebot/pkg/jwt"
)

const (
	assetsMaxAge = "public, max-age=31536000, immutable"
	staticMaxAge = "public, max-age=604800"
)

type routerConfig struct {
	metricsSvc domain.MetricsService
}

// RouterOption 配置 NewRouter 的可选依赖。
type RouterOption func(*routerConfig)

// WithMetricsService 注入资源监控服务。
func WithMetricsService(svc domain.MetricsService) RouterOption {
	return func(rc *routerConfig) {
		rc.metricsSvc = svc
	}
}

// NewRouter 装配管理后台 HTTP 路由，静态资源按请求动态读取磁盘目录。
func NewRouter(svc domain.Admin, logSvc *logsvc.Service, updateSvc domain.UpdateService, mgr *jwt.Manager, webDir string, opts ...RouterOption) *gin.Engine {
	var rc routerConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&rc)
		}
	}

	r := gin.New()
	r.Use(Recovery())
	r.Use(AccessLogger())
	r.Use(withClientIP())

	trimmedWebDir := strings.TrimSpace(webDir)

	r.GET("/ping", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"message": "pong"})
	})
	r.GET("/", func(c *gin.Context) {
		if trimmedWebDir == "" {
			c.Header("Cache-Control", "no-store")
			c.String(http.StatusNotFound, "前端静态资源未就绪，请确认 web 目录已构建或随发布包解压")
			return
		}
		homeHTML, err := fs.ReadFile(os.DirFS(trimmedWebDir), "index.html")
		if err != nil {
			c.Header("Cache-Control", "no-store")
			c.String(http.StatusNotFound, "前端静态资源未就绪，请确认 web 目录已构建或随发布包解压")
			return
		}
		if isUnbuiltViteIndex(trimmedWebDir, homeHTML) {
			c.Header("Cache-Control", "no-store")
			c.String(http.StatusNotFound, "前端静态资源未构建，请先执行前端构建或确认 web 目录已随发布包解压")
			return
		}
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/html; charset=utf-8", homeHTML)
	})
	mountStaticSubdir(r, "/assets", trimmedWebDir, "assets", assetsMaxAge)
	mountStaticSubdir(r, "/static", trimmedWebDir, "static", staticMaxAge)

	api := r.Group("/api/v1", noStoreCache(), newAPILimiter().middleware())
	newAuthHandler(svc).RegisterRoutes(api, mgr)

	authed := api.Group("", verifyAuth(mgr))
	newDirectoryHandler(svc).RegisterRoutes(authed)
	newGroupConfigHandler(svc).RegisterRoutes(authed)
	newPersonaHandler(svc).RegisterRoutes(authed)
	newGroupProfileHandler(svc).RegisterRoutes(authed)
	newJargonHandler(svc).RegisterRoutes(authed)
	newMemberFactHandler(svc).RegisterRoutes(authed)
	newStateHandler(svc).RegisterRoutes(authed)
	newSessionHandler(svc).RegisterRoutes(authed)
	newLogHandler(logSvc).RegisterRoutes(authed)
	newSystemHandler(updateSvc).RegisterRoutes(authed)
	newMetricsHandler(rc.metricsSvc).RegisterRoutes(authed)
	newPlatformHandler(svc).RegisterRoutes(authed)
	newLLMHandler(svc).RegisterRoutes(authed)
	newAgentHandler(svc).RegisterRoutes(authed)

	return r
}

// 挂载只读静态资源子目录，禁止目录列表且仅在目标文件存在时下发缓存头。
func mountStaticSubdir(r *gin.Engine, routePrefix, webDir, subDir, cacheControl string) {
	r.GET(routePrefix+"/*filepath", func(c *gin.Context) {
		rel := strings.TrimPrefix(c.Param("filepath"), "/")
		if webDir == "" || rel == "" || !fs.ValidPath(rel) {
			c.Status(http.StatusNotFound)
			return
		}
		subFS, err := fs.Sub(os.DirFS(webDir), subDir)
		if err != nil {
			c.Status(http.StatusNotFound)
			return
		}
		info, err := fs.Stat(subFS, rel)
		if err != nil || info.IsDir() {
			c.Status(http.StatusNotFound)
			return
		}
		c.Header("Cache-Control", cacheControl)
		http.StripPrefix(routePrefix, http.FileServer(http.FS(subFS))).ServeHTTP(c.Writer, c.Request)
	})
}

func isUnbuiltViteIndex(webDir string, html []byte) bool {
	if strings.Contains(string(html), "/src/main.js") {
		return true
	}
	for _, name := range []string{"vite.config.js", "vite.config.ts"} {
		if info, err := os.Stat(filepath.Join(webDir, name)); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}
