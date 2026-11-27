package boot

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mmycin/goforge/boot/server"
	"github.com/mmycin/goforge/core/config"
	"github.com/mmycin/goforge/core/database"
	_ "github.com/mmycin/goforge/core/database/drivers" // registers all DB driver factories via init()
	"github.com/mmycin/goforge/core/di"
	"github.com/mmycin/goforge/core/events"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/errgroup"
)

// Module re-exports di.Module so callers may declare modules via either boot or core/di.
type Module = di.Module

// Bind re-exports di.Bind for explicit interface bindings.
func Bind[I any](constructor any) di.Binding {
	return di.Bind[I](constructor)
}

// App holds all core application dependencies and the DI container.
type App struct {
	Config    *config.AllConfig
	Database  *database.Database
	EventBus  *events.EventBus
	Container *di.Container
	// Servers is the list of servers to run concurrently.
	// Add or remove a server here — kernel.go never needs to change again.
	Servers []server.Server
	models  []any
}

// Models returns all GORM models aggregated from every registered module.
func (app *App) Models() []any {
	if app == nil {
		return nil
	}
	out := make([]any, len(app.models))
	copy(out, app.models)
	return out
}

// New loads configuration and builds a fully wired App from the given modules.
func New(modules ...di.Module) (*App, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}
	return NewWithConfig(cfg, modules...)
}

// NewWithConfig builds a fully wired App from a pre-loaded configuration and modules.
func NewWithConfig(cfg *config.AllConfig, modules ...di.Module) (*App, error) {
	if cfg == nil {
		var err error
		cfg, err = config.Load()
		if err != nil {
			return nil, fmt.Errorf("failed to load config: %w", err)
		}
	}

	// Core infrastructure module: Database is registered before EventBus so LIFO
	// OnStop drains the EventBus before closing the database pool.
	coreModule := di.Module{
		Name: "core",
		Providers: []any{
			func() *config.AllConfig { return cfg },
			func(c *config.AllConfig, lc di.Lifecycle) (*database.Database, error) {
				db, err := database.Connect(c.DB)
				if err != nil {
					return nil, fmt.Errorf("failed to connect to database: %w", err)
				}
				lc.OnStop(func(ctx context.Context) error {
					return db.Close()
				})
				return db, nil
			},
			func(lc di.Lifecycle) *events.EventBus {
				bus := events.New()
				lc.OnStop(func(ctx context.Context) error {
					return bus.Shutdown(ctx)
				})
				return bus
			},
		},
	}

	allModules := make([]di.Module, 0, 1+len(modules))
	allModules = append(allModules, coreModule)
	allModules = append(allModules, modules...)

	container := di.New(
		di.AutoCollect[server.Router](),
		di.AutoCollect[server.GRPCRegistry](),
		di.WithModules(allModules...),
	)

	if err := container.Build(); err != nil {
		return nil, err
	}

	db, err := di.Resolve[*database.Database](container)
	if err != nil {
		_ = container.Stop(context.Background())
		return nil, err
	}

	bus, err := di.Resolve[*events.EventBus](container)
	if err != nil {
		_ = container.Stop(context.Background())
		return nil, err
	}

	routers := di.Collect[server.Router](container)
	grpcRegistries := di.Collect[server.GRPCRegistry](container)
	servers := buildServers(cfg, db, routers, grpcRegistries)

	return &App{
		Config:    cfg,
		Database:  db,
		EventBus:  bus,
		Container: container,
		Servers:   servers,
		models:    container.Models(),
	}, nil
}

// NewApp creates and bootstraps a new App instance with explicit routers and gRPC registries.
// Preserved for backwards compatibility; prefer boot.New(modules...) for modular DI.
func NewApp(httpRouters []server.Router, grpcRegistries []server.GRPCRegistry) (*App, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}

	db, err := database.Connect(cfg.DB)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	servers := buildServers(cfg, db, httpRouters, grpcRegistries)

	return &App{
		Config:   cfg,
		Database: db,
		EventBus: events.New(),
		Servers:  servers,
	}, nil
}

// NewAppWithServices creates a new App instance with pre-initialized dependencies.
// Preserved for backwards compatibility; prefer boot.NewWithConfig(cfg, modules...).
func NewAppWithServices(
	cfg *config.AllConfig,
	db *database.Database,
	bus *events.EventBus,
	servers []server.Server,
) (*App, error) {
	return &App{
		Config:   cfg,
		Database: db,
		EventBus: bus,
		Servers:  servers,
	}, nil
}

// buildServers constructs the default server slice from config.
// HTTP is always included; gRPC is added when GRPC.Enable is true.
func buildServers(cfg *config.AllConfig, db *database.Database, httpRouters []server.Router, grpcRegistries []server.GRPCRegistry) []server.Server {
	var httpOpts []server.HTTPOption
	if db != nil {
		httpOpts = append(httpOpts, server.WithReadinessCheck(db.Ping))
	}
	servers := []server.Server{
		server.NewHTTPServer(cfg, httpRouters, httpOpts...),
	}
	if cfg.GRPC.Enable {
		servers = append(servers, server.NewGRPCServer(cfg, grpcRegistries))
	}
	return servers
}

// Start runs lifecycle startup hooks, starts all registered servers concurrently,
// and coordinates graceful shutdown on SIGINT/SIGTERM.
func (app *App) Start() error {
	log.Info().Msg("Initializing GoForge Server")

	if app.Container != nil {
		startCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := app.Container.Start(startCtx)
		cancel()
		if err != nil {
			return fmt.Errorf("startup hook failed: %w", err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	g, gCtx := errgroup.WithContext(ctx)

	for _, srv := range app.Servers {
		srv := srv // capture loop variable

		// Start the server.
		g.Go(func() error {
			if err := srv.Start(); err != nil {
				log.Error().Err(err).Str("server", srv.Name()).Msg("Server failed")
				return err
			}
			return nil
		})

		// Paired shutdown goroutine.
		g.Go(func() error {
			<-gCtx.Done()
			log.Info().Str("server", srv.Name()).Msg("Shutting down server...")

			shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			if err := srv.Stop(shutdownCtx); err != nil {
				log.Error().Err(err).Str("server", srv.Name()).Msg("Server forced to shutdown")
				return err
			}
			log.Info().Str("server", srv.Name()).Msg("Server stopped gracefully")
			return nil
		})
	}

	// Wait for all servers and their shutdown goroutines to return.
	var serverErr error
	if err := g.Wait(); err != nil && err != context.Canceled {
		fmt.Fprintf(os.Stderr, "Server error: %v\n", err)
		serverErr = err
	}

	drainCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := app.Stop(drainCtx); err != nil {
		log.Warn().Err(err).Msg("Graceful shutdown encountered errors")
		if serverErr == nil {
			return err
		}
	}

	log.Info().Msg("Server shutdown complete")
	return serverErr
}

// Stop runs container shutdown hooks (draining the event bus and closing DB connections).
func (app *App) Stop(ctx context.Context) error {
	if app.Container != nil {
		return app.Container.Stop(ctx)
	}
	if app.EventBus != nil {
		if err := app.EventBus.Shutdown(ctx); err != nil {
			return err
		}
	}
	if app.Database != nil {
		return app.Database.Close()
	}
	return nil
}
