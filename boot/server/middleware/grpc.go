package middleware

import (
	"context"
	"net"
	"runtime/debug"
	"time"

	"github.com/mmycin/goforge/core/config"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// GrpcServerOptions returns unary and stream server interceptors configured with
// cfg and store (recovery, logging, AppKey authentication, and per-IP rate limiting).
func GrpcServerOptions(cfg *config.AllConfig, store *LimiterStore) []grpc.ServerOption {
	expectedKey := ""
	if cfg != nil {
		expectedKey = cfg.App.Key
	}

	return []grpc.ServerOption{
		grpc.ChainUnaryInterceptor(
			GrpcRecoveryInterceptor,
			GrpcLoggerInterceptor,
			grpcAppKeyUnaryInterceptor(expectedKey),
			grpcRateLimitUnaryInterceptor(store),
		),
		grpc.ChainStreamInterceptor(
			grpcRecoveryStreamInterceptor,
			grpcLoggerStreamInterceptor,
			grpcAppKeyStreamInterceptor(expectedKey),
			grpcRateLimitStreamInterceptor(store),
		),
	}
}

// GrpcInterceptor combines all unary interceptors using global config.
// Prefer GrpcServerOptions(cfg, store) when constructing a gRPC server.
func GrpcInterceptor() grpc.ServerOption {
	return grpc.ChainUnaryInterceptor(
		GrpcRecoveryInterceptor,
		GrpcLoggerInterceptor,
		GrpcAppKeyInterceptor,
		GrpcRateLimitInterceptor,
	)
}

func peerIP(ctx context.Context) string {
	p, ok := peer.FromContext(ctx)
	if !ok || p.Addr == nil {
		return "unknown"
	}
	raw := p.Addr.String()
	if host, _, err := net.SplitHostPort(raw); err == nil {
		return host
	}
	return raw
}

func validateGRPCAppKey(ctx context.Context, expectedKey string) error {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return status.Errorf(codes.Unauthenticated, "metadata is not provided")
	}

	values := md.Get("x-app-key")
	if len(values) == 0 {
		return status.Errorf(codes.Unauthenticated, "x-app-key is missing")
	}

	if !ValidateAppKeyValue(values[0], expectedKey) {
		return status.Errorf(codes.Unauthenticated, "invalid x-app-key")
	}
	return nil
}

func grpcAppKeyUnaryInterceptor(expectedKey string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		if err := validateGRPCAppKey(ctx, expectedKey); err != nil {
			return nil, err
		}
		return handler(ctx, req)
	}
}

func grpcAppKeyStreamInterceptor(expectedKey string) grpc.StreamServerInterceptor {
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if err := validateGRPCAppKey(ss.Context(), expectedKey); err != nil {
			return err
		}
		return handler(srv, ss)
	}
}

// GrpcAppKeyInterceptor validates x-app-key from metadata against global config.App.Key.
func GrpcAppKeyInterceptor(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
	if err := validateGRPCAppKey(ctx, config.App.Key); err != nil {
		return nil, err
	}
	return handler(ctx, req)
}

func grpcRateLimitUnaryInterceptor(store *LimiterStore) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		if store != nil && !store.Allow(peerIP(ctx)) {
			return nil, status.Errorf(codes.ResourceExhausted, "rate limit exceeded")
		}
		return handler(ctx, req)
	}
}

func grpcRateLimitStreamInterceptor(store *LimiterStore) grpc.StreamServerInterceptor {
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if store != nil && !store.Allow(peerIP(ss.Context())) {
			return status.Errorf(codes.ResourceExhausted, "rate limit exceeded")
		}
		return handler(srv, ss)
	}
}

// GrpcRateLimitInterceptor limits requests per client IP using the default store.
func GrpcRateLimitInterceptor(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
	limiter := GetLimiter(peerIP(ctx))
	if limiter != nil && !limiter.Allow() {
		return nil, status.Errorf(codes.ResourceExhausted, "rate limit exceeded")
	}
	return handler(ctx, req)
}

// GrpcLoggerInterceptor logs unary gRPC requests using zerolog.
func GrpcLoggerInterceptor(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
	start := time.Now()
	resp, err := handler(ctx, req)
	latency := time.Since(start)

	code := status.Code(err)
	ip := peerIP(ctx)

	event := log.Info()
	if err != nil {
		event = log.Error().Err(err)
	}

	event.
		Str("method", info.FullMethod).
		Str("code", code.String()).
		Str("ip", ip).
		Dur("latency", latency).
		Msg("gRPC Request")

	return resp, err
}

func grpcLoggerStreamInterceptor(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	start := time.Now()
	err := handler(srv, ss)
	latency := time.Since(start)

	code := status.Code(err)
	ip := peerIP(ss.Context())

	event := log.Info()
	if err != nil {
		event = log.Error().Err(err)
	}

	event.
		Str("method", info.FullMethod).
		Str("code", code.String()).
		Str("ip", ip).
		Dur("latency", latency).
		Msg("gRPC Request")

	return err
}

// GrpcRecoveryInterceptor recovers from panics in unary gRPC handlers.
func GrpcRecoveryInterceptor(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp interface{}, err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Error().
				Interface("panic", r).
				Str("method", info.FullMethod).
				Str("stack", string(debug.Stack())).
				Msg("gRPC Panic Recovered")
			err = status.Errorf(codes.Internal, "internal server error")
		}
	}()
	return handler(ctx, req)
}

func grpcRecoveryStreamInterceptor(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Error().
				Interface("panic", r).
				Str("method", info.FullMethod).
				Str("stack", string(debug.Stack())).
				Msg("gRPC Panic Recovered")
			err = status.Errorf(codes.Internal, "internal server error")
		}
	}()
	return handler(srv, ss)
}
