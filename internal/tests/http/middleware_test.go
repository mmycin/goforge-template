package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/mmycin/goforge/boot/server"
	"github.com/mmycin/goforge/boot/server/middleware"
	"github.com/mmycin/goforge/core/config"
	apperrors "github.com/mmycin/goforge/core/errors"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func TestCORS_WildcardNeverSetsCredentialsAndAllowsAppKey(t *testing.T) {
	r := gin.New()
	r.Use(middleware.CORSWithConfig(config.HTTPConfig{CORSAllowedOrigins: "*"}))
	r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodOptions, "/ping", nil)
	req.Header.Set("Origin", "https://example.com")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204 for OPTIONS, got %d", w.Code)
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("expected *, got %q", got)
	}
	if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Fatalf("wildcard CORS must not set Allow-Credentials, got %q", got)
	}
	if hdrs := w.Header().Get("Access-Control-Allow-Headers"); hdrs == "" {
		t.Fatal("expected Allow-Headers to be set")
	}
}

func TestCORS_ExplicitOrigins(t *testing.T) {
	r := gin.New()
	r.Use(middleware.CORSWithConfig(config.HTTPConfig{
		CORSAllowedOrigins: "https://app.example.com, https://admin.example.com",
	}))
	r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

	// Allowed origin
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req.Header.Set("Origin", "https://admin.example.com")
	r.ServeHTTP(w, req)

	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://admin.example.com" {
		t.Fatalf("expected echoed origin, got %q", got)
	}
	if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Fatalf("expected Allow-Credentials=true, got %q", got)
	}

	// Disallowed origin
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req2.Header.Set("Origin", "https://evil.example.com")
	r.ServeHTTP(w2, req2)

	if got := w2.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("disallowed origin should not be echoed, got %q", got)
	}
}

func TestAppKey_CanonicalErrorAndDebugDocsGating(t *testing.T) {
	rProd := gin.New()
	rProd.Use(middleware.AppKeyWithConfig(config.AppConfig{Key: "secret", Debug: false}))
	rProd.GET("/docs", func(c *gin.Context) { c.Status(http.StatusOK) })

	w := httptest.NewRecorder()
	rProd.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/docs", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for /docs when Debug=false, got %d", w.Code)
	}

	var body apperrors.AppError
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("expected canonical AppError JSON, got %q: %v", w.Body.String(), err)
	}
	if body.Code != "UNAUTHORIZED" {
		t.Fatalf("expected UNAUTHORIZED code, got %q", body.Code)
	}

	rDev := gin.New()
	rDev.Use(middleware.AppKeyWithConfig(config.AppConfig{Key: "secret", Debug: true}))
	rDev.GET("/docs", func(c *gin.Context) { c.Status(http.StatusOK) })

	w2 := httptest.NewRecorder()
	rDev.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, "/docs", nil))
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 for /docs when Debug=true, got %d", w2.Code)
	}
}

func TestRateLimiter_EnforcesLimitAndCanonical429(t *testing.T) {
	store := middleware.NewLimiterStore(2)
	defer store.Close()

	r := gin.New()
	r.Use(middleware.RateLimiterWithStore(store))
	r.GET("/test", func(c *gin.Context) { c.Status(http.StatusOK) })

	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.RemoteAddr = "192.0.2.10:1234"
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("request %d expected 200, got %d", i+1, w.Code)
		}
	}

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.RemoteAddr = "192.0.2.10:1234"
	r.ServeHTTP(w, req)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 3rd request, got %d", w.Code)
	}
	var body apperrors.AppError
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Code != "TOO_MANY_REQUESTS" {
		t.Fatalf("expected TOO_MANY_REQUESTS AppError, got %s", w.Body.String())
	}
}

func TestRecovery_RequestID_And_Readiness(t *testing.T) {
	cfg := &config.AllConfig{
		App: config.AppConfig{Name: "test", Version: "1.0.0", Key: "k", Debug: false},
	}

	readyErr := errors.New("db down")
	failing := true
	srv := server.NewHTTPServer(cfg, nil, server.WithReadinessCheck(func(ctx context.Context) error {
		if failing {
			return readyErr
		}
		return nil
	}))
	defer func() { _ = srv.Stop(context.Background()) }()

	engine := srv.Engine()
	engine.GET("/panic", func(c *gin.Context) {
		panic("boom")
	})

	// /ready -> 503 when failing
	wReady := httptest.NewRecorder()
	reqReady := httptest.NewRequest(http.MethodGet, "/ready", nil)
	reqReady.Header.Set("X-Request-ID", "req-123")
	engine.ServeHTTP(wReady, reqReady)
	if wReady.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for failing /ready, got %d", wReady.Code)
	}
	if got := wReady.Header().Get("X-Request-ID"); got != "req-123" {
		t.Fatalf("expected propagated X-Request-ID req-123, got %q", got)
	}

	// /ready -> 200 when healthy
	failing = false
	wReadyOK := httptest.NewRecorder()
	engine.ServeHTTP(wReadyOK, httptest.NewRequest(http.MethodGet, "/ready", nil))
	if wReadyOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for healthy /ready, got %d", wReadyOK.Code)
	}
	if wReadyOK.Header().Get("X-Request-ID") == "" {
		t.Fatal("expected generated X-Request-ID header")
	}

	// /panic -> 500 canonical AppError
	wPanic := httptest.NewRecorder()
	reqPanic := httptest.NewRequest(http.MethodGet, "/panic", nil)
	reqPanic.Header.Set("X-App-Key", "k")
	engine.ServeHTTP(wPanic, reqPanic)
	if wPanic.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on panic, got %d", wPanic.Code)
	}
	var body apperrors.AppError
	if err := json.Unmarshal(wPanic.Body.Bytes(), &body); err != nil || body.Code != "INTERNAL_SERVER_ERROR" {
		t.Fatalf("expected INTERNAL_SERVER_ERROR AppError, got %s", wPanic.Body.String())
	}
}
