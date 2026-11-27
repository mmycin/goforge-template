package server

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"sync"

	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	"github.com/mmycin/goforge/boot/server/middleware"
	"github.com/mmycin/goforge/core/config"
)

// GRPCRegistry is the interface for registering gRPC services onto a grpc.Server.
type GRPCRegistry interface {
	Register(server *grpc.Server)
}

// GRPCRegistryFunc adapts a plain registration function to GRPCRegistry.
type GRPCRegistryFunc func(server *grpc.Server)

// Register delegates to the wrapped registration function.
func (f GRPCRegistryFunc) Register(server *grpc.Server) {
	if f != nil {
		f(server)
	}
}

var (
	grpcRegistriesMu sync.RWMutex
	grpcRegistries   []GRPCRegistry
)

// RegisterGRPC registers a gRPC service registry (GRPCRegistry or func(*grpc.Server))
// to be attached when the server starts.
// Prefer providing server.GRPCRegistry via DI modules instead of global registration.
func RegisterGRPC(registry any) {
	grpcRegistriesMu.Lock()
	defer grpcRegistriesMu.Unlock()

	switch r := registry.(type) {
	case GRPCRegistry:
		if r != nil {
			grpcRegistries = append(grpcRegistries, r)
		}
	case func(*grpc.Server):
		if r != nil {
			grpcRegistries = append(grpcRegistries, GRPCRegistryFunc(r))
		}
	}
}

// GetGRPCRegistries returns a snapshot of globally registered gRPC service registries.
func GetGRPCRegistries() []GRPCRegistry {
	grpcRegistriesMu.RLock()
	defer grpcRegistriesMu.RUnlock()

	out := make([]GRPCRegistry, len(grpcRegistries))
	copy(out, grpcRegistries)
	return out
}

// GRPCServer implements the Server interface for gRPC.
type GRPCServer struct {
	server       *grpc.Server
	host         string
	port         int
	limiterStore *middleware.LimiterStore
	healthSrv    *health.Server
	initErr      error
}

// NewGRPCServer creates a new gRPC server instance.
func NewGRPCServer(cfg *config.AllConfig, registries []GRPCRegistry) *GRPCServer {
	store := middleware.NewLimiterStore(cfg.HTTP.RateLimitPerMinute)
	opts := middleware.GrpcServerOptions(cfg, store)

	var initErr error
	if cfg.GRPC.TLSEnabled {
		if cfg.GRPC.TLSCertFile == "" || cfg.GRPC.TLSKeyFile == "" {
			initErr = fmt.Errorf("gRPC TLS is enabled but GRPC_TLS_CERT_FILE and/or GRPC_TLS_KEY_FILE are not set")
		} else {
			creds, err := credentials.NewServerTLSFromFile(cfg.GRPC.TLSCertFile, cfg.GRPC.TLSKeyFile)
			if err != nil {
				initErr = fmt.Errorf("gRPC failed to load TLS credentials: %w", err)
			} else {
				opts = append(opts, grpc.Creds(creds))
			}
		}
	}

	s := grpc.NewServer(opts...)

	// Register standard gRPC health service.
	healthSrv := health.NewServer()
	healthpb.RegisterHealthServer(s, healthSrv)

	// Register all services (DI-collected + any legacy global registrations).
	legacy := GetGRPCRegistries()
	allRegistries := make([]GRPCRegistry, 0, len(registries)+len(legacy))
	allRegistries = append(allRegistries, registries...)
	allRegistries = append(allRegistries, legacy...)
	for _, registry := range allRegistries {
		if registry != nil {
			registry.Register(s)
		}
	}

	// Enable reflection if configured (useful for tools like grpcurl/Postman).
	if cfg.GRPC.Reflection {
		reflection.Register(s)
	}

	return &GRPCServer{
		server:       s,
		host:         cfg.GRPC.Host,
		port:         cfg.GRPC.Port,
		limiterStore: store,
		healthSrv:    healthSrv,
		initErr:      initErr,
	}
}

// Name returns the server identifier used in log messages.
func (s *GRPCServer) Name() string {
	return "gRPC"
}

// Start begins accepting gRPC connections. Blocks until the server stops.
func (s *GRPCServer) Start() error {
	if s.initErr != nil {
		return s.initErr
	}

	addr := net.JoinHostPort(s.host, strconv.Itoa(s.port))
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("gRPC failed to listen on %s: %w", addr, err)
	}

	if s.healthSrv != nil {
		s.healthSrv.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	}

	log.Info().Str("addr", addr).Msg("Starting gRPC server")
	return s.server.Serve(lis)
}

// Stop shuts the gRPC server down gracefully. If the context expires before
// the graceful drain completes, it forces an immediate stop.
func (s *GRPCServer) Stop(ctx context.Context) error {
	log.Info().Msg("Stopping gRPC server...")
	if s.healthSrv != nil {
		s.healthSrv.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
	}
	if s.limiterStore != nil {
		s.limiterStore.Close()
	}

	done := make(chan struct{})
	go func() {
		s.server.GracefulStop()
		close(done)
	}()

	select {
	case <-done:
		log.Info().Msg("gRPC server stopped gracefully")
	case <-ctx.Done():
		log.Warn().Msg("gRPC graceful stop timed out, forcing stop")
		s.server.Stop()
	}
	return nil
}
