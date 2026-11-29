package web

// handler/web 层职责划分（P7-001）：
//   - router.go          引擎装配 + 路由挂载（薄；不做业务）
//   - handler_auth.go    认证域 handler（注册/登录/改密/me/status）
//   - handler_group_config.go / handler_persona.go / handler_group_profile.go /
//     handler_jargon.go / handler_member_fact.go / handler_state.go  配置域 handler
//   - handler_session.go  会话窗口域 handler（P7-003：活跃会话列表 + 窗口只读查看）
//   - handler_system.go   系统更新域 handler（P8-004：版本查询 + 检查升级 + 更新进度）
//   - middleware.go      中间件：verifyAuth（JWT 鉴权）+ ipLimiter（每 IP 限流）
//   - response.go        响应编排 helper：ok / fail / handleError + ctx Key
//   - dto/request        与前端交互的请求体结构（含包络与业务码在 dto/response）
//   - 前端静态资源已迁至仓库根目录 web/（Vue 3 + Vite），运行时从 webDir 磁盘目录动态加载。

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
	// assetsMaxAge 为 Vite 带 content hash 产物的强缓存时长。
	assetsMaxAge = "public, max-age=31536000, immutable"
	// staticMaxAge 为公共静态插画资源的浏览器缓存时长；磁盘模式同时支持 Last-Modified / 304 协商。
	staticMaxAge = "public, max-age=604800"
)

// NewRouter 构建管理后端 gin 路由。
//   - 免鉴权：GET /ping（存活探针）、GET / 与 /assets/* / /static/*（前端页与静态资源）、认证域的 register/login/status；
//   - /api/v1 其余路由统一经 verifyAuth（4011）+ apiLimiter（每 IP 令牌桶，429）；
//     各配置域路由由独立 Handler 的 RegisterRoutes 挂载（决策 D11：单一 web 包 + 每域一文件），
//     日志浏览域依赖 service/log（logSvc），与配置管理链路分离。
//   - webDir 为前端构建产物目录；每次请求按需读取磁盘文件，不持有长生命周期目录句柄，避免影响 Windows 自更新替换。
//
// admin.enabled=false 时 main 侧不调用本函数（回退仅 /ping 的 newWebServer）。
func NewRouter(svc domain.Admin, logSvc *logsvc.Service, updateSvc domain.UpdateService, mgr *jwt.Manager, webDir string) *gin.Engine {
	r := gin.New()
	r.Use(Recovery())
	r.Use(AccessLogger())
	r.Use(withClientIP())

	trimmedWebDir := strings.TrimSpace(webDir)

	// 存活探针 + 前端页（磁盘动态读取，缺失时优雅降级为 404 提示，不阻断 API）。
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

	// API：各职责域 handler 挂载自己的路由。
	// 每 IP 限流挂在**整个 /api/v1 组**（含 auth 域自建的已鉴权子组，避免漏挂）：
	// register/login 另叠加更紧的 authLimiter（2/s、burst 10），有效速率取两者中更紧者。
	api := r.Group("/api/v1", noStoreCache(), newAPILimiter().middleware())
	newAuthHandler(svc).RegisterRoutes(api, mgr)

	authed := api.Group("", verifyAuth(mgr))
	newGroupConfigHandler(svc).RegisterRoutes(authed)
	newPersonaHandler(svc).RegisterRoutes(authed)
	newGroupProfileHandler(svc).RegisterRoutes(authed)
	newJargonHandler(svc).RegisterRoutes(authed)
	newMemberFactHandler(svc).RegisterRoutes(authed)
	newStateHandler(svc).RegisterRoutes(authed)
	newSessionHandler(svc).RegisterRoutes(authed)
	newLogHandler(logSvc).RegisterRoutes(authed)
	newSystemHandler(updateSvc).RegisterRoutes(authed)
	newPlatformHandler(svc).RegisterRoutes(authed)
	newLLMHandler(svc).RegisterRoutes(authed)
	newAgentHandler(svc).RegisterRoutes(authed)

	return r
}

// mountStaticSubdir 挂载只读静态资源子目录，禁止目录列表且仅在文件校验存在后下发缓存头。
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
