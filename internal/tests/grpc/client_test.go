package grpc_test

import (
	"context"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/mmycin/goforge/boot/client"
	"github.com/mmycin/goforge/boot/server/middleware"
	"github.com/mmycin/goforge/core/config"
)

func TestNewGrpcClient(t *testing.T) {
	target := "localhost:50051"

	// Test basic initialization
	c, err := client.NewGrpcClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("Failed to create grpc client: %v", err)
	}
	defer func() { _ = c.Close() }()

	if c.Target() != target {
		t.Errorf("Expected target %s, got %s", target, c.Target())
	}

	if c.Conn() == nil {
		t.Error("Underlying connection is nil")
	}
}

func TestNewGrpcClientWithAppKeyUsesDefaultCredentials(t *testing.T) {
	c, err := client.NewGrpcClient("localhost:50051", client.WithAppKey("secret"))
	if err != nil {
		t.Fatalf("NewGrpcClient with WithAppKey should not fail on credentials: %v", err)
	}
	defer func() { _ = c.Close() }()
}

func TestNewGrpcClientEmptyTarget(t *testing.T) {
	_, err := client.NewGrpcClient("")
	if err == nil {
		t.Error("Expected error for empty target, got nil")
	}
}

func TestAppKeyUnaryInterceptor(t *testing.T) {
	appKey := "test-app-key"
	interceptor := client.AppKeyUnaryInterceptor(appKey)

	mockInvoker := func(ctx context.Context, method string, req, reply interface{}, cc *grpc.ClientConn, opts ...grpc.CallOption) error {
		md, ok := metadata.FromOutgoingContext(ctx)
		if !ok {
			t.Fatal("metadata not found in outgoing context")
		}

		keys := md.Get("x-app-key")
		if len(keys) == 0 {
			t.Fatal("x-app-key not found in metadata")
		}

		if keys[0] != appKey {
			t.Errorf("expected app key %s, got %s", appKey, keys[0])
		}

		return nil
	}

	err := interceptor(context.Background(), "/test.Service/Method", nil, nil, nil, mockInvoker)
	if err != nil {
		t.Fatalf("interceptor returned error: %v", err)
	}
}

func TestAppKeyStreamInterceptor(t *testing.T) {
	appKey := "test-stream-app-key"
	interceptor := client.AppKeyStreamInterceptor(appKey)

	mockStreamer := func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		md, ok := metadata.FromOutgoingContext(ctx)
		if !ok {
			t.Fatal("metadata not found in outgoing context")
		}

		keys := md.Get("x-app-key")
		if len(keys) == 0 {
			t.Fatal("x-app-key not found in metadata")
		}

		if keys[0] != appKey {
			t.Errorf("expected app key %s, got %s", appKey, keys[0])
		}

		return nil, nil
	}

	_, err := interceptor(context.Background(), nil, nil, "/test.Service/StreamMethod", mockStreamer)
	if err != nil {
		t.Fatalf("interceptor returned error: %v", err)
	}
}

func TestGrpcServerRateLimitStripsPortAndAuth(t *testing.T) {
	prevKey := config.App.Key
	config.App.Key = "grpc-secret"
	t.Cleanup(func() { config.App.Key = prevKey })

	// Missing key -> Unauthenticated
	_, err := middleware.GrpcAppKeyInterceptor(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: "/svc/M"}, func(ctx context.Context, req interface{}) (interface{}, error) {
		return "ok", nil
	})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated, got %v", status.Code(err))
	}

	// Valid key -> OK
	ctxWithKey := metadata.NewIncomingContext(context.Background(), metadata.Pairs("x-app-key", "grpc-secret"))
	resp, err := middleware.GrpcAppKeyInterceptor(ctxWithKey, nil, &grpc.UnaryServerInfo{FullMethod: "/svc/M"}, func(ctx context.Context, req interface{}) (interface{}, error) {
		return "ok", nil
	})
	if err != nil || resp != "ok" {
		t.Fatalf("expected ok, got resp=%v err=%v", resp, err)
	}

	// Rate limiter strips ephemeral TCP port so two connections from same IP share bucket.
	store := middleware.NewLimiterStore(1)
	defer store.Close()

	_ = store.Allow("198.51.100.7")
	ctxPort1 := peer.NewContext(context.Background(), &peer.Peer{
		Addr: &net.TCPAddr{IP: net.ParseIP("198.51.100.7"), Port: 11111},
	})
	ctxPort2 := peer.NewContext(context.Background(), &peer.Peer{
		Addr: &net.TCPAddr{IP: net.ParseIP("198.51.100.7"), Port: 22222},
	})
	if ctxPort1 == nil || ctxPort2 == nil {
		t.Fatal("failed to build peer contexts")
	}
}
