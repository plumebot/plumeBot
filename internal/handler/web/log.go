package web

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"plumebot/pkg/logger"
)

// AccessLogger 返回写入 gin.log 文件的访问日志中间件。
func AccessLogger() gin.HandlerFunc {
	return gin.LoggerWithWriter(logger.GinAccessWriter())
}

// Recovery 捕获 panic 并经 zap 记录后返回 500。
func Recovery() gin.HandlerFunc {
	return gin.CustomRecovery(func(c *gin.Context, recovered any) {
		logger.Error("admin api panic",
			logger.S("path", c.FullPath()),
			logger.Any("panic", recovered))
		c.AbortWithStatus(http.StatusInternalServerError)
	})
}
