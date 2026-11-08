package console

import (
	"fmt"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
)

// Message used for Gin route-registration events. prettyWriter renders these
// with a dedicated route-table layout.
const ginRouteMsg = "Route"

// setupGinDebugOutput redirects Gin's debug-mode output ([GIN-debug] route
// table and warnings) through the global zerolog logger so it is formatted
// and colorized like every other log line.
func setupGinDebugOutput() {
	gin.DebugPrintRouteFunc = func(httpMethod, absolutePath, handlerName string, nuHandlers int) {
		log.Info().
			Str("method", httpMethod).
			Str("path", absolutePath).
			Str("handler", shortHandlerName(handlerName)).
			Int("handlers", nuHandlers).
			Msg(ginRouteMsg)
	}

	gin.DebugPrintFunc = func(format string, values ...any) {
		msg := strings.TrimSpace(fmt.Sprintf(format, values...))
		if msg == "" {
			return
		}
		if rest, ok := strings.CutPrefix(msg, "[WARNING] "); ok {
			// Gin's warnings are multi-line hints; keep only the headline.
			if i := strings.IndexByte(rest, '\n'); i >= 0 {
				rest = rest[:i]
			}
			log.Warn().Str("source", "gin").Msg(strings.TrimSpace(rest))
			return
		}
		log.Debug().Str("source", "gin").Msg(msg)
	}
}

// shortHandlerName trims the import path and method-value suffix from a
// handler name, e.g.
//
//	github.com/x/internal/services/todo.(*TodoHandler).GetAll-fm -> todo.(*TodoHandler).GetAll
func shortHandlerName(name string) string {
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	return strings.TrimSuffix(name, "-fm")
}
