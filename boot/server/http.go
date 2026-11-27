package server

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"

	"github.com/mmycin/goforge/boot/server/middleware"
	"github.com/mmycin/goforge/core/config"
	apperrors "github.com/mmycin/goforge/core/errors"
)

// Server is the common interface every server type must satisfy.
// Implement this interface to plug a new server kind (HTTP, gRPC, GraphQL, …)
// into the application without touching boot/kernel.go.
type Server interface {
	// Name returns a human-readable identifier used in log messages.
	Name() string
	// Start begins accepting connections. It must block until the server
	// is stopped or encounters a fatal error.
	Start() error
	// Stop shuts the server down gracefully. The provided context sets the
	// deadline; implementations should force-stop when the context expires.
	Stop(ctx context.Context) error
}

// Router interface for service route registration.
type Router interface {
	Register(engine *gin.Engine)
}

// HTTPOption configures optional behavior on HTTPServer.
type HTTPOption func(*httpServerOptions)

type httpServerOptions struct {
	readinessCheck func(context.Context) error
	limiterStore   *middleware.LimiterStore
}

// WithReadinessCheck registers a readiness probe function (e.g., DB ping)
// invoked by the /ready endpoint.
func WithReadinessCheck(fn func(context.Context) error) HTTPOption {
	return func(o *httpServerOptions) {
		o.readinessCheck = fn
	}
}

// WithLimiterStore overrides the rate-limiter store used by HTTPServer.
func WithLimiterStore(store *middleware.LimiterStore) HTTPOption {
	return func(o *httpServerOptions) {
		o.limiterStore = store
	}
}

// HTTPServer represents the HTTP server.
type HTTPServer struct {
	engine       *gin.Engine
	server       *http.Server
	tlsConfig    *config.HTTPConfig
	limiterStore *middleware.LimiterStore
	ownsStore    bool
}

// NewHTTPServer creates a new HTTP server instance.
func NewHTTPServer(cfg *config.AllConfig, routers []Router, opts ...HTTPOption) *HTTPServer {
	if !cfg.App.Debug {
		gin.SetMode(gin.ReleaseMode)
	}

	var opt httpServerOptions
	for _, fn := range opts {
		if fn != nil {
			fn(&opt)
		}
	}

	ownsStore := false
	store := opt.limiterStore
	if store == nil {
		store = middleware.NewLimiterStore(cfg.HTTP.RateLimitPerMinute)
		ownsStore = true
	}

	engine := gin.New()
	configureTrustedProxies(engine, cfg.HTTP.TrustedProxies)

	// Core middleware stack
	engine.Use(middleware.Recovery())
	engine.Use(middleware.RequestID())
	engine.Use(middleware.CustomLogger())
	engine.Use(middleware.CORSWithConfig(cfg.HTTP))
	engine.Use(middleware.RateLimiterWithStore(store))
	engine.Use(middleware.ErrorHandler())

	// Liveness endpoint (Public)
	engine.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"status":  "healthy",
			"service": cfg.App.Name,
			"version": cfg.App.Version,
		})
	})

	// Readiness endpoint (Public)
	engine.GET("/ready", func(c *gin.Context) {
		if opt.readinessCheck != nil {
			ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
			defer cancel()
			if err := opt.readinessCheck(ctx); err != nil {
				_ = c.Error(apperrors.ErrServiceUnavailable("service dependencies are not ready").Wrap(err))
				return
			}
		}
		c.JSON(http.StatusOK, gin.H{
			"status":  "ready",
			"service": cfg.App.Name,
			"version": cfg.App.Version,
		})
	})

	// Apply AppKey middleware globally for all subsequent routes
	engine.Use(middleware.AppKeyWithConfig(cfg.App))

	// Register all service routers
	for _, router := range routers {
		if router != nil {
			router.Register(engine)
		}
	}

	readHeaderTimeout := cfg.HTTP.ReadHeaderTimeout
	if readHeaderTimeout <= 0 {
		readHeaderTimeout = 10 * time.Second
	}
	readTimeout := cfg.HTTP.ReadTimeout
	if readTimeout <= 0 {
		readTimeout = 30 * time.Second
	}
	writeTimeout := cfg.HTTP.WriteTimeout
	if writeTimeout <= 0 {
		writeTimeout = 30 * time.Second
	}
	idleTimeout := cfg.HTTP.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = 120 * time.Second
	}

	addr := fmt.Sprintf("%s:%d", cfg.App.Host, cfg.App.Port)
	srv := &http.Server{
		Addr:              addr,
		Handler:           engine,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    1 << 20, // 1 MiB
	}

	if cfg.HTTP.TLSEnabled {
		srv.TLSConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
		}
	}

	return &HTTPServer{
		engine:       engine,
		server:       srv,
		tlsConfig:    &cfg.HTTP,
		limiterStore: store,
		ownsStore:    ownsStore,
	}
}

func configureTrustedProxies(engine *gin.Engine, raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		_ = engine.SetTrustedProxies(nil)
		return
	}
	var proxies []string
	for _, p := range strings.Split(raw, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			proxies = append(proxies, p)
		}
	}
	if err := engine.SetTrustedProxies(proxies); err != nil {
		log.Warn().Err(err).Str("trusted_proxies", raw).Msg("Invalid TRUSTED_PROXIES configuration, trusting none")
		_ = engine.SetTrustedProxies(nil)
	}
}

// Name returns the server identifier used in log messages.
func (s *HTTPServer) Name() string {
	if s.tlsConfig != nil && s.tlsConfig.TLSEnabled {
		return "HTTPS"
	}
	return "HTTP"
}

// Start starts the HTTP server (plain HTTP or HTTPS depending on config).
func (s *HTTPServer) Start() error {
	if s.tlsConfig != nil && s.tlsConfig.TLSEnabled {
		if s.tlsConfig.TLSCertFile == "" || s.tlsConfig.TLSKeyFile == "" {
			return fmt.Errorf("TLS is enabled but TLS_CERT_FILE and/or TLS_KEY_FILE are not set")
		}
		log.Info().Str("addr", s.server.Addr).Msg("Starting HTTPS server")
		if err := s.server.ListenAndServeTLS(s.tlsConfig.TLSCertFile, s.tlsConfig.TLSKeyFile); err != nil && err != http.ErrServerClosed {
			return fmt.Errorf("HTTPS server ListenAndServeTLS failed: %w", err)
		}
		return nil
	}

	log.Info().Str("addr", s.server.Addr).Msg("Starting HTTP server")
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("HTTP server ListenAndServe failed: %w", err)
	}
	return nil
}

// Stop stops the HTTP server and cleans up its owned rate-limiter store.
func (s *HTTPServer) Stop(ctx context.Context) error {
	if s.ownsStore && s.limiterStore != nil {
		s.limiterStore.Close()
	}
	return s.server.Shutdown(ctx)
}

// Engine returns the underlying Gin engine.
func (s *HTTPServer) Engine() *gin.Engine {
	return s.engine
}
