package middleware

import (
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

	"github.com/mmycin/goforge/core/config"
	apperrors "github.com/mmycin/goforge/core/errors"
)

const (
	defaultMaxLimiterClients = 10000
	defaultLimiterIdleTTL    = 3 * time.Minute
)

type clientLimiter struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// LimiterStore manages per-client token-bucket rate limiters with bounded
// capacity and lifecycle-managed background cleanup.
type LimiterStore struct {
	limitPerMinute int
	maxClients     int
	mu             sync.Mutex
	clients        map[string]*clientLimiter
	stopCh         chan struct{}
	closeOnce      sync.Once
}

// NewLimiterStore creates a new LimiterStore for the given per-minute request limit.
// A limit <= 0 disables rate limiting. Call Close() on shutdown to stop cleanup.
func NewLimiterStore(limitPerMinute int) *LimiterStore {
	s := &LimiterStore{
		limitPerMinute: limitPerMinute,
		maxClients:     defaultMaxLimiterClients,
		clients:        make(map[string]*clientLimiter),
		stopCh:         make(chan struct{}),
	}
	if limitPerMinute > 0 {
		go s.cleanupLoop()
	}
	return s
}

// Close stops the background cleanup goroutine. Safe to call multiple times.
func (s *LimiterStore) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		close(s.stopCh)
	})
}

// GetLimiter returns the rate.Limiter for key, or nil if rate limiting is disabled.
func (s *LimiterStore) GetLimiter(key string) *rate.Limiter {
	if s == nil || s.limitPerMinute <= 0 {
		return nil
	}

	now := time.Now()

	s.mu.Lock()
	defer s.mu.Unlock()

	if v, exists := s.clients[key]; exists {
		v.lastSeen = now
		return v.limiter
	}

	if len(s.clients) >= s.maxClients {
		s.evictLocked(now)
	}

	limiter := rate.NewLimiter(rate.Limit(float64(s.limitPerMinute)/60.0), s.limitPerMinute)
	s.clients[key] = &clientLimiter{limiter: limiter, lastSeen: now}
	return limiter
}

// Allow reports whether a request from key is within the rate limit.
func (s *LimiterStore) Allow(key string) bool {
	limiter := s.GetLimiter(key)
	if limiter == nil {
		return true
	}
	return limiter.Allow()
}

func (s *LimiterStore) evictLocked(now time.Time) {
	// First sweep expired entries.
	for k, v := range s.clients {
		if now.Sub(v.lastSeen) > defaultLimiterIdleTTL {
			delete(s.clients, k)
		}
	}
	if len(s.clients) < s.maxClients {
		return
	}
	// If still at capacity, evict the oldest entry.
	var oldestKey string
	var oldestTime time.Time
	first := true
	for k, v := range s.clients {
		if first || v.lastSeen.Before(oldestTime) {
			oldestKey = k
			oldestTime = v.lastSeen
			first = false
		}
	}
	if !first {
		delete(s.clients, oldestKey)
	}
}

func (s *LimiterStore) cleanupLoop() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopCh:
			return
		case now := <-ticker.C:
			s.mu.Lock()
			for k, v := range s.clients {
				if now.Sub(v.lastSeen) > defaultLimiterIdleTTL {
					delete(s.clients, k)
				}
			}
			s.mu.Unlock()
		}
	}
}

var (
	defaultStoreOnce sync.Once
	defaultStore     *LimiterStore
)

func getDefaultStore() *LimiterStore {
	defaultStoreOnce.Do(func() {
		defaultStore = NewLimiterStore(config.HTTP.RateLimitPerMinute)
	})
	return defaultStore
}

// GetLimiter returns a rate limiter for the given IP from the default store.
func GetLimiter(ip string) *rate.Limiter {
	return getDefaultStore().GetLimiter(ip)
}

// RateLimiterWithStore returns a gin.HandlerFunc that limits requests per client IP
// using the provided LimiterStore and responds with a canonical AppError on 429.
func RateLimiterWithStore(store *LimiterStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		if store != nil && !store.Allow(c.ClientIP()) {
			apperrors.Respond(c, apperrors.ErrTooManyRequests("rate limit exceeded, please try again later"))
			c.Abort()
			return
		}
		c.Next()
	}
}

// RateLimiter returns a gin.HandlerFunc that limits requests per IP using the default store.
func RateLimiter() gin.HandlerFunc {
	return RateLimiterWithStore(getDefaultStore())
}
