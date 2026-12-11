package web

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain/entity"
	"plumebot/internal/handler/web/dto/response"
	"plumebot/pkg/logger"
)

const ctxKeyUsername = "web.username"

func ok(c *gin.Context, data any) {
	c.JSON(http.StatusOK, response.Envelope{Code: response.CodeOK, Message: "ok", Data: data})
}

func fail(c *gin.Context, httpStatus, code int, msg string) {
	c.JSON(httpStatus, response.Envelope{Code: code, Message: msg})
}

func handleError(c *gin.Context, err error) {
	var ve *entity.ValidationError
	var ce *entity.ConflictError
	switch {
	case errors.Is(err, entity.ErrNotFound):
		fail(c, http.StatusNotFound, response.CodeNotFound, "目标不存在")
	case errors.As(err, &ce) && strings.TrimSpace(ce.Error()) != "":
		fail(c, http.StatusConflict, response.CodeConflict, ce.Error())
	case errors.Is(err, entity.ErrConflict):
		fail(c, http.StatusConflict, response.CodeConflict, "资源冲突，请刷新后重试")
	case errors.As(err, &ve):
		fail(c, http.StatusBadRequest, response.CodeBadRequest, err.Error())
	case errors.Is(err, entity.ErrAlreadyRegistered):
		fail(c, http.StatusForbidden, response.CodeForbidden, "已存在管理员账号，注册入口已关闭")
	case errors.Is(err, entity.ErrInvalidCredentials):
		fail(c, http.StatusUnauthorized, response.CodeUnauthorized, "用户名或密码错误")
	case errors.Is(err, entity.ErrWrongOldPassword):
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "旧密码不正确")
	case errors.Is(err, entity.ErrUpdateDisabled):
		msg := strings.TrimSpace(strings.TrimPrefix(err.Error(), entity.ErrUpdateDisabled.Error()+":"))
		if msg == "" || msg == entity.ErrUpdateDisabled.Error() {
			msg = "当前环境已禁用在线更新"
		}
		fail(c, http.StatusForbidden, response.CodeForbidden, msg)
	case errors.Is(err, entity.ErrUpdateInProgress):
		fail(c, http.StatusConflict, response.CodeConflict, "已有正在执行的系统更新或重启任务")
	case errors.Is(err, entity.ErrNoUpgradeAvailable):
		fail(c, http.StatusBadRequest, response.CodeBadRequest, "未找到匹配当前平台的可升级版本")
	case errors.Is(err, entity.ErrUpstreamUnavailable):
		logger.From(c.Request.Context()).Warn("连接更新源失败", logger.Err(err))
		fail(c, http.StatusBadGateway, response.CodeInternal, "无法连接更新源，请检查网络或配置镜像加速（update.mirrors / proxy_url）")
	case errors.Is(err, entity.ErrRateLimited):
		msg := strings.TrimSpace(err.Error())
		if msg == "" || msg == entity.ErrRateLimited.Error() {
			msg = "请求过于频繁，请稍后再试"
		}
		fail(c, http.StatusTooManyRequests, response.CodeBadRequest, msg)
	case errors.Is(err, entity.ErrDirectorySyncFailed):
		msg := strings.TrimSpace(err.Error())
		if msg == "" || msg == entity.ErrDirectorySyncFailed.Error() {
			msg = "同步平台名称失败，请稍后重试或点击「更改」手动设置"
		}
		fail(c, http.StatusBadGateway, response.CodeInternal, msg)
	default:
		logger.Error("admin api 内部错误", logger.Err(err))
		fail(c, http.StatusInternalServerError, response.CodeInternal, "内部错误")
	}
}
