package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/mmycin/goforge/core/config"
)

const defaultCORSAllowedHeaders = "Content-Type, Content-Length, Accept-Encoding, X-CSRF-Token, Authorization, X-App-Key, X-Request-ID, accept, origin, Cache-Control, X-Requested-With"
const defaultCORSAllowedMethods = "POST, OPTIONS, GET, PUT, DELETE, PATCH"

// CORSWithConfig returns a middleware for handling CORS using the provided HTTPConfig.
// When CORSAllowedOrigins is "*" (or empty), Access-Control-Allow-Credentials is never set.
// When explicit comma-separated origins are configured, only matching origins are echoed
// with Vary: Origin and Access-Control-Allow-Credentials: true.
func CORSWithConfig(cfg config.HTTPConfig) gin.HandlerFunc {
	raw := strings.TrimSpace(cfg.CORSAllowedOrigins)
	if raw == "" {
		raw = "*"
	}

	wildcard := false
	allowed := make(map[string]struct{})
	for _, part := range strings.Split(raw, ",") {
		origin := strings.TrimSpace(part)
		if origin == "" {
			continue
		}
		if origin == "*" {
			wildcard = true
		} else {
			allowed[origin] = struct{}{}
		}
	}

	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")

		if wildcard {
			c.Writer.Header().Set("Access-Control-Allow-Origin", "*")
		} else if origin != "" {
			if _, ok := allowed[origin]; ok {
				c.Writer.Header().Set("Access-Control-Allow-Origin", origin)
				c.Writer.Header().Add("Vary", "Origin")
				c.Writer.Header().Set("Access-Control-Allow-Credentials", "true")
			}
		}

		c.Writer.Header().Set("Access-Control-Allow-Headers", defaultCORSAllowedHeaders)
		c.Writer.Header().Set("Access-Control-Allow-Methods", defaultCORSAllowedMethods)

		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		c.Next()
	}
}

// CORS returns a middleware for handling CORS using global config.HTTP.
func CORS() gin.HandlerFunc {
	return CORSWithConfig(config.HTTP)
}
