package unit_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"google.golang.org/grpc"

	"github.com/mmycin/goforge/boot/server"
	"github.com/mmycin/goforge/core/di"
	"github.com/mmycin/goforge/core/events"
)

// ── Shared test types ─────────────────────────────────────────────────────────

type testDB struct {
	DSN    string
	Closed bool
}

type testRepo struct {
	DB *testDB
}

type testService struct {
	Repo *testRepo
}

type testHandler struct {
	Svc *testService
}

type testRoutes struct {
	Name  string
	Order *[]string
}

func (r *testRoutes) Register(engine *gin.Engine) {
	if r.Order != nil {
		*r.Order = append(*r.Order, r.Name)
	}
	engine.GET("/"+r.Name, func(c *gin.Context) {
		c.String(http.StatusOK, r.Name)
	})
}

type testGRPC struct {
	Name  string
	Order *[]string
}

func (g *testGRPC) Register(s *grpc.Server) {
	if g.Order != nil {
		*g.Order = append(*g.Order, g.Name)
	}
}

type userFinder interface {
	FindName(id uint) string
}

type concreteUserFinder struct {
	DB *testDB
}

func (f *concreteUserFinder) FindName(id uint) string {
	return fmt.Sprintf("user-%d", id)
}

type userConsumer struct {
	Finder userFinder
}

type cycleA struct{ B *cycleB }
type cycleB struct{ A *cycleA }

type cycle3A struct{ B *cycle3B }
type cycle3B struct{ C *cycle3C }
type cycle3C struct{ A *cycle3A }

type testEvent struct{ Msg string }

type testEventListener struct {
	Received *[]string
}

func (l *testEventListener) Handle(ctx context.Context, e testEvent) error {
	*l.Received = append(*l.Received, e.Msg)
	return nil
}

type testModelA struct{ ID uint }
type testModelB struct{ ID uint }

// ── 18 Required DI Unit Tests ─────────────────────────────────────────────────

func TestDI_1_BasicConstructorInjection(t *testing.T) {
	c := di.New(di.WithModules(di.Module{
		Name: "basic",
		Providers: []any{
			func() *testDB { return &testDB{DSN: "sqlite://mem"} },
			func(db *testDB) *testRepo { return &testRepo{DB: db} },
		},
	}))

	if err := c.Build(); err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}

	repo, err := di.Resolve[*testRepo](c)
	if err != nil {
		t.Fatalf("failed to resolve *testRepo: %v", err)
	}
	if repo.DB == nil || repo.DB.DSN != "sqlite://mem" {
		t.Fatalf("expected injected DB with DSN sqlite://mem, got %+v", repo.DB)
	}
}

func TestDI_2_RecursiveDependencyResolution(t *testing.T) {
	c := di.New(di.WithModules(di.Module{
		Name: "recursive",
		Providers: []any{
			// Intentionally declared out of dependency order to verify topological resolution.
			func(svc *testService) *testHandler { return &testHandler{Svc: svc} },
			func(repo *testRepo) *testService { return &testService{Repo: repo} },
			func(db *testDB) *testRepo { return &testRepo{DB: db} },
			func() *testDB { return &testDB{DSN: "pg://local"} },
		},
	}))

	if err := c.Build(); err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}

	handler, err := di.Resolve[*testHandler](c)
	if err != nil {
		t.Fatalf("failed to resolve *testHandler: %v", err)
	}
	if handler.Svc == nil || handler.Svc.Repo == nil || handler.Svc.Repo.DB == nil {
		t.Fatalf("expected full dependency chain to be resolved, got %+v", handler)
	}
	if handler.Svc.Repo.DB.DSN != "pg://local" {
		t.Fatalf("unexpected DSN: %s", handler.Svc.Repo.DB.DSN)
	}
}

func TestDI_3_SharedSingletonInstances(t *testing.T) {
	ctorCalls := 0
	type consumerOne struct{ Repo *testRepo }
	type consumerTwo struct{ Repo *testRepo }

	c := di.New(di.WithModules(
		di.Module{
			Name: "core",
			Providers: []any{
				func() *testDB { return &testDB{DSN: "shared"} },
				func(db *testDB) *testRepo {
					ctorCalls++
					return &testRepo{DB: db}
				},
			},
		},
		di.Module{
			Name: "consumers",
			Providers: []any{
				func(r *testRepo) *consumerOne { return &consumerOne{Repo: r} },
				func(r *testRepo) *consumerTwo { return &consumerTwo{Repo: r} },
			},
		},
	))

	if err := c.Build(); err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	if ctorCalls != 1 {
		t.Fatalf("expected *testRepo constructor to run once, ran %d times", ctorCalls)
	}

	one, err := di.Resolve[*consumerOne](c)
	if err != nil {
		t.Fatal(err)
	}
	two, err := di.Resolve[*consumerTwo](c)
	if err != nil {
		t.Fatal(err)
	}
	if one.Repo != two.Repo {
		t.Fatalf("expected both consumers to receive identical *testRepo pointer (%p vs %p)", one.Repo, two.Repo)
	}
}

func TestDI_4_InterfaceBasedInjection(t *testing.T) {
	c := di.New(di.WithModules(di.Module{
		Name: "iface",
		Providers: []any{
			func() *testDB { return &testDB{DSN: "iface"} },
			di.Bind[userFinder](func(db *testDB) *concreteUserFinder {
				return &concreteUserFinder{DB: db}
			}),
			func(f userFinder) *userConsumer { return &userConsumer{Finder: f} },
		},
	}))

	if err := c.Build(); err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}

	consumer, err := di.Resolve[*userConsumer](c)
	if err != nil {
		t.Fatalf("resolve consumer: %v", err)
	}
	if consumer.Finder.FindName(42) != "user-42" {
		t.Fatalf("unexpected FindName output: %s", consumer.Finder.FindName(42))
	}

	// Concrete type should NOT be implicitly bound when using Bind[I] (unless BindBoth is used).
	if _, err := di.Resolve[*concreteUserFinder](c); err == nil {
		t.Fatalf("expected concrete type not to be registered separately when using Bind[I]")
	}

	// BindBoth registers both interface and concrete type pointing to the same singleton.
	c2 := di.New(di.WithModules(di.Module{
		Name: "iface-both",
		Providers: []any{
			func() *testDB { return &testDB{DSN: "both"} },
			di.BindBoth[userFinder](func(db *testDB) *concreteUserFinder {
				return &concreteUserFinder{DB: db}
			}),
		},
	}))
	if err := c2.Build(); err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	ifaceInst, err := di.Resolve[userFinder](c2)
	if err != nil {
		t.Fatal(err)
	}
	concInst, err := di.Resolve[*concreteUserFinder](c2)
	if err != nil {
		t.Fatal(err)
	}
	if ifaceInst != concInst {
		t.Fatalf("expected BindBoth to share identical singleton instance")
	}
}

func TestDI_5_MissingDependencyDetection(t *testing.T) {
	newTodoSvc := func(db *testDB) *testRepo { return &testRepo{DB: db} }

	c := di.New(di.WithModules(di.Module{
		Name:      "todo",
		Providers: []any{newTodoSvc},
	}))

	err := c.Build()
	if err == nil {
		t.Fatal("expected missing dependency error, got nil")
	}
	msg := err.Error()
	if !strings.Contains(msg, "DI: missing dependency") ||
		!strings.Contains(msg, "*unit_test.testDB") ||
		!strings.Contains(msg, "Module: todo") {
		t.Fatalf("unexpected missing dependency error format:\n%s", msg)
	}
}

func TestDI_6_CircularDependencyDetection(t *testing.T) {
	// 2-node cycle
	c2 := di.New(di.WithModules(di.Module{
		Name: "cycle2",
		Providers: []any{
			func(b *cycleB) *cycleA { return &cycleA{B: b} },
			func(a *cycleA) *cycleB { return &cycleB{A: a} },
		},
	}))
	err := c2.Build()
	if err == nil {
		t.Fatal("expected circular dependency error for 2-node cycle")
	}
	if !strings.Contains(err.Error(), "DI: circular dependency detected") || !strings.Contains(err.Error(), "->") {
		t.Fatalf("unexpected 2-node cycle error:\n%s", err.Error())
	}

	// 3-node cycle
	c3 := di.New(di.WithModules(di.Module{
		Name: "cycle3",
		Providers: []any{
			func(b *cycle3B) *cycle3A { return &cycle3A{B: b} },
			func(c *cycle3C) *cycle3B { return &cycle3B{C: c} },
			func(a *cycle3A) *cycle3C { return &cycle3C{A: a} },
		},
	}))
	err3 := c3.Build()
	if err3 == nil {
		t.Fatal("expected circular dependency error for 3-node cycle")
	}
	if !strings.Contains(err3.Error(), "DI: circular dependency detected") {
		t.Fatalf("unexpected 3-node cycle error:\n%s", err3.Error())
	}
}

func TestDI_7_DuplicateProviderDetection(t *testing.T) {
	c := di.New(di.WithModules(
		di.Module{
			Name:      "todo",
			Providers: []any{func() *testDB { return &testDB{} }},
		},
		di.Module{
			Name:      "another-module",
			Providers: []any{func() *testDB { return &testDB{} }},
		},
	))

	err := c.Build()
	if err == nil {
		t.Fatal("expected duplicate provider error, got nil")
	}
	msg := err.Error()
	if !strings.Contains(msg, "DI: duplicate provider registration") ||
		!strings.Contains(msg, "*unit_test.testDB") ||
		!strings.Contains(msg, "todo") ||
		!strings.Contains(msg, "another-module") {
		t.Fatalf("unexpected duplicate provider error:\n%s", msg)
	}
}

func TestDI_8_ConstructorErrors(t *testing.T) {
	boom := errors.New("db connection refused")

	c := di.New(di.WithModules(di.Module{
		Name: "failing",
		Providers: []any{
			func() (*testDB, error) {
				return nil, boom
			},
		},
	}))

	err := c.Build()
	if err == nil {
		t.Fatal("expected constructor error, got nil")
	}
	if !errors.Is(err, boom) {
		t.Fatalf("expected wrapped boom error, got: %v", err)
	}

	// Unsupported constructor signature should fail cleanly instead of panicking.
	badSig := di.New(di.WithModules(di.Module{
		Name: "bad-sig",
		Providers: []any{
			func() {}, // 0 return values
		},
	}))
	if err := badSig.Build(); err == nil || !strings.Contains(err.Error(), "DI: invalid provider signature") {
		t.Fatalf("expected invalid provider signature error, got: %v", err)
	}
}

func TestDI_9_InvokeExecution(t *testing.T) {
	invoked := false
	var gotDSN string

	c := di.New(di.WithModules(di.Module{
		Name: "invoker",
		Providers: []any{
			func() *testDB { return &testDB{DSN: "invoked-db"} },
		},
		Invokes: []any{
			func(db *testDB) {
				invoked = true
				gotDSN = db.DSN
			},
		},
	}))

	if err := c.Build(); err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	if !invoked || gotDSN != "invoked-db" {
		t.Fatalf("expected invoke to run with injected dependency (invoked=%v, dsn=%q)", invoked, gotDSN)
	}
}

func TestDI_10_InvokeErrorPropagation(t *testing.T) {
	invokeErr := errors.New("listener setup failed")

	c := di.New(di.WithModules(di.Module{
		Name: "invoker-err",
		Providers: []any{
			func() *testDB { return &testDB{} },
		},
		Invokes: []any{
			func(db *testDB) error {
				return invokeErr
			},
		},
	}))

	err := c.Build()
	if err == nil {
		t.Fatal("expected invoke error to propagate")
	}
	if !errors.Is(err, invokeErr) {
		t.Fatalf("expected wrapped invokeErr, got: %v", err)
	}
}

func TestDI_11_AutomaticHTTPRouteCollection(t *testing.T) {
	var order []string

	c := di.New(
		di.AutoCollect[server.Router](),
		di.WithModules(
			di.Module{
				Name: "mod-a",
				Providers: []any{
					func() *testRoutes { return &testRoutes{Name: "alpha", Order: &order} },
				},
			},
			di.Module{
				Name: "mod-b",
				Providers: []any{
					di.Bind[server.Router](func() *testRoutes {
						return &testRoutes{Name: "beta", Order: &order}
					}),
				},
			},
		),
	)

	if err := c.Build(); err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}

	routers := di.Collect[server.Router](c)
	if len(routers) != 2 {
		t.Fatalf("expected 2 routers collected, got %d", len(routers))
	}

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	for _, r := range routers {
		r.Register(engine)
	}

	if len(order) != 2 || order[0] != "alpha" || order[1] != "beta" {
		t.Fatalf("expected deterministic registration order [alpha beta], got %v", order)
	}

	for _, path := range []string{"/alpha", "/beta"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		engine.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 for %s, got %d", path, w.Code)
		}
	}
}

func TestDI_12_AutomaticGRPCRegistryCollection(t *testing.T) {
	var order []string

	c := di.New(
		di.AutoCollect[server.GRPCRegistry](),
		di.WithModules(
			di.Module{
				Name: "grpc-a",
				Providers: []any{
					func() *testGRPC { return &testGRPC{Name: "svcA", Order: &order} },
				},
			},
			di.Module{
				Name: "grpc-b",
				Providers: []any{
					di.Bind[server.GRPCRegistry](func() *testGRPC {
						return &testGRPC{Name: "svcB", Order: &order}
					}),
				},
			},
		),
	)

	if err := c.Build(); err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}

	registries := di.Collect[server.GRPCRegistry](c)
	if len(registries) != 2 {
		t.Fatalf("expected 2 gRPC registries collected, got %d", len(registries))
	}

	gs := grpc.NewServer()
	for _, reg := range registries {
		reg.Register(gs)
	}

	if len(order) != 2 || order[0] != "svcA" || order[1] != "svcB" {
		t.Fatalf("expected deterministic gRPC order [svcA svcB], got %v", order)
	}
}

func TestDI_13_AutomaticEventListenerRegistration(t *testing.T) {
	var received []string

	c := di.New(di.WithModules(
		di.Module{
			Name: "bus",
			Providers: []any{
				func(lc di.Lifecycle) *events.EventBus {
					bus := events.New()
					lc.OnStop(func(ctx context.Context) error { return bus.Shutdown(ctx) })
					return bus
				},
			},
		},
		di.Module{
			Name: "listener-mod",
			Invokes: []any{
				func(bus *events.EventBus) error {
					l := &testEventListener{Received: &received}
					events.On(bus, "test.topic", l)
					// Duplicate registration of the same listener type on the same topic must be ignored.
					events.On(bus, "test.topic", l)
					return nil
				},
			},
		},
	))

	if err := c.Build(); err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	defer func() { _ = c.Stop(context.Background()) }()

	bus, err := di.Resolve[*events.EventBus](c)
	if err != nil {
		t.Fatal(err)
	}
	if got := bus.ListenerCount("test.topic"); got != 1 {
		t.Fatalf("expected duplicate listener registration to be prevented (count=1), got %d", got)
	}

	if err := events.DispatchSync(context.Background(), bus, "test.topic", testEvent{Msg: "hello"}); err != nil {
		t.Fatalf("DispatchSync failed: %v", err)
	}
	if len(received) != 1 || received[0] != "hello" {
		t.Fatalf("expected listener to receive [hello] once, got %v", received)
	}
}

func TestDI_14_ModelAggregation(t *testing.T) {
	mod1 := di.Module{
		Name:   "m1",
		Models: []any{&testModelA{}},
	}
	mod2 := di.Module{
		Name:   "m2",
		Models: []any{&testModelB{}, &testModelA{}}, // duplicate testModelA should be deduplicated
	}

	models := di.CollectModels(mod1, mod2)
	if len(models) != 2 {
		t.Fatalf("expected 2 deduplicated models, got %d", len(models))
	}
	if _, ok := models[0].(*testModelA); !ok {
		t.Fatalf("expected first model to be *testModelA, got %T", models[0])
	}
	if _, ok := models[1].(*testModelB); !ok {
		t.Fatalf("expected second model to be *testModelB, got %T", models[1])
	}

	c := di.New(di.WithModules(mod1, mod2))
	if len(c.Models()) != 2 {
		t.Fatalf("expected Container.Models() to return 2 models, got %d", len(c.Models()))
	}
}

func TestDI_15_StartupAndShutdownHooks(t *testing.T) {
	var trace []string

	c := di.New(di.WithModules(
		di.Module{
			Name: "first",
			Providers: []any{
				func(lc di.Lifecycle) *testDB {
					lc.Append(di.Hook{
						OnStart: func(ctx context.Context) error {
							trace = append(trace, "start:db")
							return nil
						},
						OnStop: func(ctx context.Context) error {
							trace = append(trace, "stop:db")
							return nil
						},
					})
					return &testDB{}
				},
			},
		},
		di.Module{
			Name: "second",
			Providers: []any{
				func(db *testDB, lc di.Lifecycle) *testRepo {
					lc.Append(di.Hook{
						OnStart: func(ctx context.Context) error {
							trace = append(trace, "start:repo")
							return nil
						},
						OnStop: func(ctx context.Context) error {
							trace = append(trace, "stop:repo")
							return nil
						},
					})
					return &testRepo{DB: db}
				},
			},
		},
	))

	if err := c.Build(); err != nil {
		t.Fatalf("build failed: %v", err)
	}
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	if err := c.Stop(context.Background()); err != nil {
		t.Fatalf("stop failed: %v", err)
	}

	want := "start:db,start:repo,stop:repo,stop:db"
	if got := strings.Join(trace, ","); got != want {
		t.Fatalf("expected lifecycle order %q, got %q", want, got)
	}
}

func TestDI_16_CleanupAfterInitializationFailures(t *testing.T) {
	dbClosed := false
	failErr := errors.New("second component failed")

	// Case A: Failure during Build (constructor #2 fails after constructor #1 registered OnStop).
	c := di.New(di.WithModules(di.Module{
		Name: "cleanup",
		Providers: []any{
			func(lc di.Lifecycle) *testDB {
				db := &testDB{}
				lc.OnStop(func(ctx context.Context) error {
					db.Closed = true
					dbClosed = true
					return nil
				})
				return db
			},
			func(db *testDB) (*testRepo, error) {
				return nil, failErr
			},
		},
	}))

	err := c.Build()
	if !errors.Is(err, failErr) {
		t.Fatalf("expected failErr, got %v", err)
	}
	if !dbClosed {
		t.Fatal("expected OnStop cleanup hook to run after Build failure")
	}

	// Case B: Failure during Start (hook #2 fails after hook #1 started).
	var stopOrder []string
	c2 := di.New(di.WithModules(di.Module{
		Name: "start-rollback",
		Providers: []any{
			func(lc di.Lifecycle) *testDB {
				lc.Append(di.Hook{
					OnStart: func(ctx context.Context) error { return nil },
					OnStop:  func(ctx context.Context) error { stopOrder = append(stopOrder, "stopped:1"); return nil },
				})
				return &testDB{}
			},
			func(db *testDB, lc di.Lifecycle) *testRepo {
				lc.Append(di.Hook{
					OnStart: func(ctx context.Context) error { return failErr },
					OnStop:  func(ctx context.Context) error { stopOrder = append(stopOrder, "stopped:2"); return nil },
				})
				return &testRepo{DB: db}
			},
		},
	}))
	if err := c2.Build(); err != nil {
		t.Fatal(err)
	}
	if err := c2.Start(context.Background()); !errors.Is(err, failErr) {
		t.Fatalf("expected Start failure, got %v", err)
	}
	if len(stopOrder) != 1 || stopOrder[0] != "stopped:1" {
		t.Fatalf("expected rollback of hook 1 only, got %v", stopOrder)
	}
}

func TestDI_17_MultipleIndependentModules(t *testing.T) {
	type billingSvc struct{ Currency string }
	type auditSvc struct{ Enabled bool }

	c := di.New(di.WithModules(
		di.Module{
			Name:      "billing",
			Providers: []any{func() *billingSvc { return &billingSvc{Currency: "USD"} }},
		},
		di.Module{
			Name:      "audit",
			Providers: []any{func() *auditSvc { return &auditSvc{Enabled: true} }},
		},
	))

	if err := c.Build(); err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}

	b, err := di.Resolve[*billingSvc](c)
	if err != nil || b.Currency != "USD" {
		t.Fatalf("billing resolve failed: %+v, %v", b, err)
	}
	a, err := di.Resolve[*auditSvc](c)
	if err != nil || !a.Enabled {
		t.Fatalf("audit resolve failed: %+v, %v", a, err)
	}
}

func TestDI_18_CrossModuleDependencies(t *testing.T) {
	type userSvc struct{ Name string }
	type orderSvc struct {
		Users *userSvc
	}

	c := di.New(di.WithModules(
		di.Module{
			Name:      "user",
			Providers: []any{func() *userSvc { return &userSvc{Name: "alice"} }},
		},
		di.Module{
			Name:      "order",
			Providers: []any{func(u *userSvc) *orderSvc { return &orderSvc{Users: u} }},
		},
	))

	if err := c.Build(); err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}

	u, err := di.Resolve[*userSvc](c)
	if err != nil {
		t.Fatal(err)
	}
	o, err := di.Resolve[*orderSvc](c)
	if err != nil {
		t.Fatal(err)
	}
	if o.Users != u || o.Users.Name != "alice" {
		t.Fatalf("expected cross-module shared *userSvc pointer, got %+v", o.Users)
	}
}
