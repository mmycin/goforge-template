package client

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"time"
)

// HttpClient defines the interface for our generic HTTP client.
type HttpClient interface {
	Do(req *http.Request) (*http.Response, error)
	Get(url string) (*http.Response, error)
	Post(url string, contentType string, body []byte) (*http.Response, error)
}

// DefaultHttpClient is the concrete implementation of the HttpClient interface.
type DefaultHttpClient struct {
	client *http.Client
	apiKey string
}

// HttpOption defines a function type for configuring the DefaultHttpClient.
type HttpOption func(*DefaultHttpClient)

// WithTimeout sets a custom timeout for the HTTP client.
func WithTimeout(timeout time.Duration) HttpOption {
	return func(c *DefaultHttpClient) {
		c.client.Timeout = timeout
	}
}

// WithHttpAppKey sets the X-App-Key header for all requests.
func WithHttpAppKey(apiKey string) HttpOption {
	return func(c *DefaultHttpClient) {
		c.apiKey = apiKey
	}
}

// NewHttpClient creates and initializes a new DefaultHttpClient.
func NewHttpClient(opts ...HttpOption) HttpClient {
	c := &DefaultHttpClient{
		client: &http.Client{
			Timeout: 10 * time.Second,
		},
	}

	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}

	return c
}

// Do executes an HTTP request, cloning it before adding the X-App-Key header
// so caller-owned requests are never mutated.
func (c *DefaultHttpClient) Do(req *http.Request) (*http.Response, error) {
	if c.apiKey != "" {
		req = req.Clone(req.Context())
		req.Header.Set("X-App-Key", c.apiKey)
	}
	return c.client.Do(req)
}

// Get issues a GET request to the specified URL.
func (c *DefaultHttpClient) Get(url string) (*http.Response, error) {
	return c.GetWithContext(context.Background(), url)
}

// GetWithContext issues a context-aware GET request to the specified URL.
func (c *DefaultHttpClient) GetWithContext(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create GET request: %w", err)
	}
	return c.Do(req)
}

// Post issues a POST request with the given content type and body bytes.
func (c *DefaultHttpClient) Post(url string, contentType string, body []byte) (*http.Response, error) {
	return c.PostWithContext(context.Background(), url, contentType, body)
}

// PostWithContext issues a context-aware POST request with the given content type and body bytes.
func (c *DefaultHttpClient) PostWithContext(ctx context.Context, url string, contentType string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create POST request: %w", err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return c.Do(req)
}
