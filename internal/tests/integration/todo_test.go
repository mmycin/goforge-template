package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/mmycin/goforge/boot"
	"github.com/mmycin/goforge/boot/server"
	"github.com/mmycin/goforge/core/config"
	"github.com/mmycin/goforge/internal/services/todo"
)

func TestTodo_CRUD_ErrorMapping_And_AsyncAudit(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const appKey = "todo-test-key"
	cfg := &config.AllConfig{
		App: config.AppConfig{
			Name:    "todo-test",
			Version: "1.0.0",
			Host:    "127.0.0.1",
			Port:    0,
			Key:     appKey,
		},
		DB: config.DBConfig{
			Connection: "sqlite",
			Name:       filepath.Join(t.TempDir(), "todo.db"),
		},
	}

	app, err := boot.NewWithConfig(cfg, todo.Module())
	if err != nil {
		t.Fatalf("boot.NewWithConfig failed: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.Stop(ctx)
	}()

	gormDB, err := app.Database.GetGorm()
	if err != nil {
		t.Fatal(err)
	}
	if err := gormDB.AutoMigrate(app.Models()...); err != nil {
		t.Fatal(err)
	}

	engine := app.Servers[0].(*server.HTTPServer).Engine()

	doReq := func(method, path string, payload any, cancelCtx bool) *httptest.ResponseRecorder {
		var bodyBytes []byte
		if payload != nil {
			bodyBytes, _ = json.Marshal(payload)
		}
		ctx, cancel := context.WithCancel(context.Background())
		req := httptest.NewRequest(method, path, bytes.NewReader(bodyBytes)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-App-Key", appKey)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if cancelCtx {
			cancel() // Simulate HTTP server canceling request context immediately on return
		} else {
			defer cancel()
		}
		return w
	}

	// 1. Create without trailing slash; cancel request ctx immediately to verify async audit survives.
	wCreate := doReq(http.MethodPost, "/api/todos", map[string]string{
		"title":       "Write tests",
		"description": "Cover CRUD and async audit",
	}, true)
	if wCreate.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", wCreate.Code, wCreate.Body.String())
	}

	var createResp struct {
		Data todo.Todo `json:"data"`
	}
	if err := json.Unmarshal(wCreate.Body.Bytes(), &createResp); err != nil {
		t.Fatal(err)
	}
	id := createResp.Data.ID

	// 2. GetAll without trailing slash
	wList := doReq(http.MethodGet, "/api/todos", nil, false)
	if wList.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /api/todos, got %d", wList.Code)
	}

	// 3. GetByID (existing & missing)
	if w := doReq(http.MethodGet, fmt.Sprintf("/api/todos/%d", id), nil, false); w.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /api/todos/%d, got %d", id, w.Code)
	}
	if w := doReq(http.MethodGet, "/api/todos/99999", nil, false); w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing todo, got %d", w.Code)
	}

	// 4. Update (existing & missing)
	if w := doReq(http.MethodPut, fmt.Sprintf("/api/todos/%d", id), map[string]string{
		"title":       "Updated",
		"description": "Updated desc",
	}, false); w.Code != http.StatusOK {
		t.Fatalf("expected 200 on PUT, got %d", w.Code)
	}
	if w := doReq(http.MethodPut, "/api/todos/99999", map[string]string{
		"title":       "Updated",
		"description": "Updated desc",
	}, false); w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on PUT missing todo, got %d", w.Code)
	}

	// 5. Delete (existing -> 200, second delete -> 404)
	if w := doReq(http.MethodDelete, fmt.Sprintf("/api/todos/%d", id), nil, false); w.Code != http.StatusOK {
		t.Fatalf("expected 200 on DELETE, got %d", w.Code)
	}
	if w := doReq(http.MethodDelete, fmt.Sprintf("/api/todos/%d", id), nil, false); w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on second DELETE, got %d", w.Code)
	}

	// 6. Verify exactly 3 audit logs were persisted (created, updated, deleted — not a 4th on 404 delete).
	deadline := time.Now().Add(2 * time.Second)
	var auditCount int64
	for time.Now().Before(deadline) {
		gormDB.Model(&todo.AuditLog{}).Count(&auditCount)
		if auditCount >= 3 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if auditCount != 3 {
		t.Fatalf("expected 3 audit logs, got %d", auditCount)
	}
}
