package middleware

import (
	"runtime/debug"

	"github.com/gin-gonic/gin"
	apperrors "github.com/mmycin/goforge/core/errors"
	"github.com/rs/zerolog/log"
)

// Recovery returns a middleware that recovers from panics, logs the panic and
// stack trace, and returns a canonical 500 AppError JSON response.
func Recovery() gin.HandlerFunc {
	return gin.CustomRecovery(func(c *gin.Context, recovered interface{}) {
		ev := log.Error().
			Interface("panic", recovered).
			Str("method", c.Request.Method).
			Str("path", c.Request.URL.Path).
			Str("stack", string(debug.Stack()))
		if reqID := RequestIDFromContext(c.Request.Context()); reqID != "" {
			ev = ev.Str("request_id", reqID)
		}
		ev.Msg("HTTP Panic Recovered")

		if !c.Writer.Written() {
			apperrors.Respond(c, apperrors.ErrInternalServer("an unexpected error occurred"))
		}
		c.Abort()
	})
}
