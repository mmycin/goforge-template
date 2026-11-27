package middleware

import (
	"crypto/subtle"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/mmycin/goforge/core/config"
	apperrors "github.com/mmycin/goforge/core/errors"
)

// ValidateAppKeyValue checks if provided matches expected in constant time.
// Empty keys are always rejected.
func ValidateAppKeyValue(provided, expected string) bool {
	if provided == "" || expected == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}

// ValidateAppKey checks if the provided key matches the global config.App.Key.
func ValidateAppKey(key string) bool {
	return ValidateAppKeyValue(key, config.App.Key)
}

// AppKeyWithConfig checks for the X-App-Key header and validates it against cfg.Key.
// Documentation paths (/api/docs, /openapi, /docs) are public only when cfg.Debug is true.
func AppKeyWithConfig(cfg config.AppConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		if cfg.Debug {
			path := c.Request.URL.Path
			if strings.HasPrefix(path, "/api/docs") || strings.HasPrefix(path, "/openapi") || strings.HasPrefix(path, "/docs") {
				c.Next()
				return
			}
		}

		key := c.GetHeader("X-App-Key")
		if !ValidateAppKeyValue(key, cfg.Key) {
			apperrors.Respond(c, apperrors.ErrUnauthorized("invalid or missing App Key"))
			c.Abort()
			return
		}

		c.Next()
	}
}

// AppKey checks for X-App-Key header and validates it against global config.App.
func AppKey() gin.HandlerFunc {
	return AppKeyWithConfig(config.App)
}
