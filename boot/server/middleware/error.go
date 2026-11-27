package middleware

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"

	apperrors "github.com/mmycin/goforge/core/errors"
)

// ErrorHandler is a Gin middleware that catches any error set on the context
// via c.Error(), logs internal failures, and writes a standardized JSON response.
//
// This middleware must be placed AFTER Recovery() so panics are already
// handled before we inspect context errors.
func ErrorHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()

		// Nothing to do if no errors were attached or a response was already sent.
		if len(c.Errors) == 0 || c.Writer.Written() {
			return
		}

		lastErr := c.Errors.Last().Err
		reqID := RequestIDFromContext(c.Request.Context())

		var appErr *apperrors.AppError
		if errors.As(lastErr, &appErr) {
			if appErr.HTTPStatus >= http.StatusInternalServerError {
				ev := log.Error().
					Err(appErr).
					Str("code", appErr.Code).
					Str("method", c.Request.Method).
					Str("path", c.Request.URL.Path)
				if reqID != "" {
					ev = ev.Str("request_id", reqID)
				}
				ev.Msg("HTTP internal error")
			}
			c.JSON(appErr.HTTPStatus, appErr)
			return
		}

		// Unexpected non-AppError: log full error and return generic 500.
		ev := log.Error().
			Err(lastErr).
			Str("method", c.Request.Method).
			Str("path", c.Request.URL.Path)
		if reqID != "" {
			ev = ev.Str("request_id", reqID)
		}
		ev.Msg("HTTP unhandled error")

		apperrors.Respond(c, apperrors.ErrInternalServer("an unexpected error occurred"))
	}
}
