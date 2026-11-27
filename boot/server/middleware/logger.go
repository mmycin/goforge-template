package middleware

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
)

// CustomLogger logs HTTP requests via zerolog using status-appropriate levels.
func CustomLogger() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		raw := c.Request.URL.RawQuery

		c.Next()

		latency := time.Since(start)
		clientIP := c.ClientIP()
		method := c.Request.Method
		statusCode := c.Writer.Status()

		if raw != "" {
			path = path + "?" + raw
		}

		ev := log.Info()
		switch {
		case statusCode >= http.StatusInternalServerError:
			ev = log.Error()
		case statusCode >= http.StatusBadRequest:
			ev = log.Warn()
		}

		if reqID := RequestIDFromContext(c.Request.Context()); reqID != "" {
			ev = ev.Str("request_id", reqID)
		}

		ev.
			Str("method", method).
			Str("path", path).
			Int("status", statusCode).
			Str("ip", clientIP).
			Dur("latency", latency).
			Msg("HTTP Request")
	}
}
