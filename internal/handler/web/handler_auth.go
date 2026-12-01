package web

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain"
	"plumebot/internal/handler/web/dto/request"
	"plumebot/internal/handler/web/dto/response"
	"plumebot/pkg/jwt"
)

// AuthHandler 处理管理员认证与密码管理请求。
type AuthHandler struct {
	svc     domain.Admin
	limiter *ipLimiter
}

func newAuthHandler(svc domain.Admin) *AuthHandler {
	return &AuthHandler{svc: svc, limiter: newIPLimiter(authRateLimit, authBurst)}
}

// RegisterRoutes 注册认证相关路由。
func (h *AuthHandler) RegisterRoutes(g *gin.RouterGroup, mgr *jwt.Manager) {
	g.POST("/auth/register", h.limiter.middleware(), h.register)
	g.POST("/auth/login", h.limiter.middleware(), h.login)
	g.GET("/auth/status", h.authStatus)

	authed := g.Group("", verifyAuth(mgr))
	authed.PUT("/auth/password", h.changePassword)
	authed.GET("/auth/me", h.me)
}

func (h *AuthHandler) register(c *gin.Context) {
	var req request.Auth
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	res, err := h.svc.Register(c.Request.Context(), req.Username, req.Password)
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.Auth{Token: res.Token, TokenType: res.TokenType, ExpiresAt: res.ExpiresAt})
}

func (h *AuthHandler) login(c *gin.Context) {
	var req request.Auth
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	res, err := h.svc.Login(c.Request.Context(), req.Username, req.Password)
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.Auth{Token: res.Token, TokenType: res.TokenType, ExpiresAt: res.ExpiresAt})
}

func (h *AuthHandler) changePassword(c *gin.Context) {
	var req request.ChangePassword
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "请求体格式错误")
		return
	}
	username := c.GetString(ctxKeyUsername)
	if err := h.svc.ChangePassword(c.Request.Context(), username, req.OldPassword, req.NewPassword); err != nil {
		handleError(c, err)
		return
	}
	ok(c, nil)
}

func (h *AuthHandler) me(c *gin.Context) {
	username := c.GetString(ctxKeyUsername)
	ok(c, response.Me{Username: username})
}

func (h *AuthHandler) authStatus(c *gin.Context) {
	registered, err := h.svc.AuthStatus(c.Request.Context())
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, response.Status{Registered: registered})
}
