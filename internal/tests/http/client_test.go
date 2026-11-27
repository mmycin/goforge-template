package http_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mmycin/goforge/boot/client"
)

func TestHttpClient_Do_AddsHeaderWithoutMutatingCallerRequest(t *testing.T) {
	apiKey := "test-api-key"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotKey := r.Header.Get("X-App-Key"); gotKey != apiKey {
			t.Errorf("expected X-App-Key %s, got %s", apiKey, gotKey)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	httpClient := client.NewHttpClient(client.WithHttpAppKey(apiKey))

	req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatalf("Do failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected status OK, got %v", resp.Status)
	}
	if req.Header.Get("X-App-Key") != "" {
		t.Errorf("expected caller request not to be mutated, got X-App-Key=%q", req.Header.Get("X-App-Key"))
	}
}

func TestHttpClient_Get_And_Post(t *testing.T) {
	apiKey := "test-api-key"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotKey := r.Header.Get("X-App-Key"); gotKey != apiKey {
			t.Errorf("expected X-App-Key %s, got %s", apiKey, gotKey)
		}
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			if string(b) != `{"ok":true}` {
				t.Errorf("unexpected body: %s", string(b))
			}
			if r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("unexpected content-type: %s", r.Header.Get("Content-Type"))
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	httpClient := client.NewHttpClient(client.WithHttpAppKey(apiKey))

	resp, err := httpClient.Get(srv.URL)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected status OK, got %v", resp.Status)
	}

	postResp, err := httpClient.Post(srv.URL, "application/json", []byte(`{"ok":true}`))
	if err != nil {
		t.Fatalf("Post failed: %v", err)
	}
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK {
		t.Errorf("expected status OK for Post, got %v", postResp.Status)
	}

	defaultClient := httpClient.(*client.DefaultHttpClient)
	ctxResp, err := defaultClient.GetWithContext(context.Background(), srv.URL)
	if err != nil {
		t.Fatalf("GetWithContext failed: %v", err)
	}
	_ = ctxResp.Body.Close()
}
