package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/mmycin/goforge/boot"
	"github.com/mmycin/goforge/boot/server"
	"github.com/mmycin/goforge/core/config"
	"github.com/mmycin/goforge/core/database"
	"github.com/mmycin/goforge/core/di"
	"github.com/mmycin/goforge/core/events"
	"github.com/mmycin/goforge/internal/services/todo"
	"google.golang.org/grpc"
)

// ── Simulated User Module ─────────────────────────────────────────────────────

type User struct {
	ID    uint   `gorm:"primaryKey;autoIncrement" json:"id"`
	Email string `gorm:"size:255;not null" json:"email"`
}

type UserService struct {
	db *database.Database
}

func NewUserService(db *database.Database) *UserService {
	return &UserService{db: db}
}

func (s *UserService) Summary() string {
	return "user-service-ok"
}

type UserRoutes struct {
	svc *UserService
}

func NewUserRoutes(svc *UserService) *UserRoutes {
	return &UserRoutes{svc: svc}
}

func (r *UserRoutes) Register(engine *gin.Engine) {
	engine.GET("/api/users", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"service": r.svc.Summary()})
	})
}

func userModule() di.Module {
	return di.Module{
		Name:      "user",
		Providers: []any{NewUserService, NewUserRoutes},
		Models:    []any{&User{}},
	}
}

// ── Simulated Product Module (depends on UserService + Database + EventBus) ────

type Product struct {
	ID    uint   `gorm:"primaryKey;autoIncrement" json:"id"`
	Title string `gorm:"size:255;not null" json:"title"`
}

type ProductService struct {
	db    *database.Database
	bus   *events.EventBus
	users *UserService
}

func NewProductService(db *database.Database, bus *events.EventBus, users *UserService) *ProductService {
	return &ProductService{db: db, bus: bus, users: users}
}

type ProductRoutes struct {
	svc *ProductService
}

func NewProductRoutes(svc *ProductService) *ProductRoutes {
	return &ProductRoutes{svc: svc}
}

func (r *ProductRoutes) Register(engine *gin.Engine) {
	engine.GET("/api/products", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"user_dep": r.svc.users.Summary(),
			"has_bus":  r.svc.bus != nil,
		})
	})
}

type ProductGRPC struct {
	registered *bool
}

func NewProductGRPC(registered *bool) *ProductGRPC {
	return &ProductGRPC{registered: registered}
}

func (g *ProductGRPC) Register(s *grpc.Server) {
	if g.registered != nil {
		*g.registered = true
	}
}

func productModule(grpcFlag *bool) di.Module {
	return di.Module{
		Name: "product",
		Providers: []any{
			NewProductService,
			NewProductRoutes,
			func() *ProductGRPC { return NewProductGRPC(grpcFlag) },
		},
		Models: []any{&Product{}},
	}
}

// ── Multi-Module Integration Test (Todo + User + Product) ─────────────────────

func TestDI_MultiModuleIntegration_TodoUserProduct(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const testAppKey = "test-app-key"
	prevAppKey := config.App.Key
	config.App.Key = testAppKey
	t.Cleanup(func() {
		config.App.Key = prevAppKey
	})

	cfg := &config.AllConfig{
		App: config.AppConfig{
			Name:    "goforge-test",
			Version: "1.0.0",
			Host:    "127.0.0.1",
			Port:    0,
			Debug:   false,
			Key:     testAppKey,
		},
		DB: config.DBConfig{
			Connection: "sqlite",
			Name:       filepath.Join(t.TempDir(), "test.db"),
		},
		GRPC: config.GRPCConfig{
			Enable: false,
		},
	}

	grpcRegistered := false
	app, err := boot.NewWithConfig(
		cfg,
		todo.Module(),
		userModule(),
		productModule(&grpcRegistered),
	)
	if err != nil {
		t.Fatalf("boot.NewWithConfig failed: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := app.Stop(ctx); err != nil {
			t.Errorf("app.Stop failed: %v", err)
		}
	}()

	// 1. Verify GORM models were aggregated from all 3 modules (Todo, AuditLog, User, Product).
	if got := len(app.Models()); got != 4 {
		t.Fatalf("expected 4 aggregated models across Todo+User+Product, got %d", got)
	}

	gormDB, err := app.Database.GetGorm()
	if err != nil {
		t.Fatalf("GetGorm failed: %v", err)
	}
	if err := gormDB.AutoMigrate(app.Models()...); err != nil {
		t.Fatalf("AutoMigrate failed: %v", err)
	}

	// 2. Verify HTTP routers were collected from all modules and serve requests.
	httpSrv, ok := app.Servers[0].(*server.HTTPServer)
	if !ok {
		t.Fatalf("expected *server.HTTPServer as Servers[0], got %T", app.Servers[0])
	}
	engine := httpSrv.Engine()

	// Test User module endpoint
	wUser := httptest.NewRecorder()
	reqUser := httptest.NewRequest(http.MethodGet, "/api/users", nil)
	reqUser.Header.Set("X-App-Key", testAppKey)
	engine.ServeHTTP(wUser, reqUser)
	if wUser.Code != http.StatusOK || !bytes.Contains(wUser.Body.Bytes(), []byte("user-service-ok")) {
		t.Fatalf("unexpected /api/users response: code=%d body=%s", wUser.Code, wUser.Body.String())
	}

	// Test Product module endpoint (cross-module dependency on UserService)
	wProd := httptest.NewRecorder()
	reqProd := httptest.NewRequest(http.MethodGet, "/api/products", nil)
	reqProd.Header.Set("X-App-Key", testAppKey)
	engine.ServeHTTP(wProd, reqProd)
	if wProd.Code != http.StatusOK || !bytes.Contains(wProd.Body.Bytes(), []byte("user-service-ok")) {
		t.Fatalf("unexpected /api/products response: code=%d body=%s", wProd.Code, wProd.Body.String())
	}

	// Test Todo docs endpoint
	wDocs := httptest.NewRecorder()
	reqDocs := httptest.NewRequest(http.MethodGet, "/api/todo/health", nil)
	reqDocs.Header.Set("X-App-Key", testAppKey)
	engine.ServeHTTP(wDocs, reqDocs)
	if wDocs.Code != http.StatusOK {
		t.Fatalf("unexpected /api/todo/health status: %d", wDocs.Code)
	}

	// 3. Create a Todo via HTTP and verify DB persistence + async EventBus AuditLog listener.
	body, _ := json.Marshal(map[string]string{
		"title":       "Verify Modular DI",
		"description": "Integration test across todo, user, and product modules",
	})
	wCreate := httptest.NewRecorder()
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/todos/", bytes.NewReader(body))
	reqCreate.Header.Set("Content-Type", "application/json")
	reqCreate.Header.Set("X-App-Key", testAppKey)
	engine.ServeHTTP(wCreate, reqCreate)
	if wCreate.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created for POST /api/todos/, got %d: %s", wCreate.Code, wCreate.Body.String())
	}

	// Wait briefly for the async event listener goroutine to persist AuditLog.
	deadline := time.Now().Add(2 * time.Second)
	var auditCount int64
	for time.Now().Before(deadline) {
		gormDB.Model(&todo.AuditLog{}).Count(&auditCount)
		if auditCount >= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if auditCount != 1 {
		t.Fatalf("expected 1 AuditLog row written by automatic todo listener, got %d", auditCount)
	}

	// 4. Verify gRPC registry collection works with NewGRPCServer.
	grpcRegs := di.Collect[server.GRPCRegistry](app.Container)
	if len(grpcRegs) != 1 {
		t.Fatalf("expected 1 GRPCRegistry collected, got %d", len(grpcRegs))
	}
	_ = server.NewGRPCServer(cfg, grpcRegs)
	if !grpcRegistered {
		t.Fatal("expected collected GRPCRegistry.Register to execute in NewGRPCServer")
	}
}
