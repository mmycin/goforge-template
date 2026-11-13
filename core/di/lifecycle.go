package di

import (
	"context"
	"errors"
	"sync"
)

// Hook defines optional startup and shutdown callbacks executed by the container.
type Hook struct {
	OnStart func(ctx context.Context) error
	OnStop  func(ctx context.Context) error
}

// Lifecycle coordinates component startup and graceful shutdown in LIFO order.
type Lifecycle interface {
	Append(hook Hook)
	OnStart(fn func(ctx context.Context) error)
	OnStop(fn func(ctx context.Context) error)
}

type lifecycleManager struct {
	mu    sync.Mutex
	hooks []Hook
}

func newLifecycleManager() *lifecycleManager {
	return &lifecycleManager{}
}

func (l *lifecycleManager) Append(hook Hook) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.hooks = append(l.hooks, hook)
}

func (l *lifecycleManager) OnStart(fn func(ctx context.Context) error) {
	l.Append(Hook{OnStart: fn})
}

func (l *lifecycleManager) OnStop(fn func(ctx context.Context) error) {
	l.Append(Hook{OnStop: fn})
}

// start runs all registered OnStart hooks in registration order.
// If any OnStart hook returns an error, already-started hooks (including any
// OnStop hooks attached during initialization) are rolled back in reverse order.
func (l *lifecycleManager) start(ctx context.Context) error {
	l.mu.Lock()
	hooks := append([]Hook(nil), l.hooks...)
	l.mu.Unlock()

	for i, h := range hooks {
		if h.OnStart != nil {
			if err := h.OnStart(ctx); err != nil {
				_ = l.stopRange(ctx, i)
				return err
			}
		}
	}
	return nil
}

// stopAll runs every registered OnStop hook in reverse (LIFO) order.
func (l *lifecycleManager) stopAll(ctx context.Context) error {
	l.mu.Lock()
	n := len(l.hooks)
	l.mu.Unlock()
	return l.stopRange(ctx, n)
}

func (l *lifecycleManager) stopRange(ctx context.Context, count int) error {
	l.mu.Lock()
	hooks := append([]Hook(nil), l.hooks...)
	if count > len(hooks) {
		count = len(hooks)
	}
	// Clear stopped hooks up to count so repeated stops are idempotent.
	remaining := append([]Hook(nil), hooks[count:]...)
	l.hooks = remaining
	l.mu.Unlock()

	var errs []error
	for i := count - 1; i >= 0; i-- {
		if hooks[i].OnStop != nil {
			if err := hooks[i].OnStop(ctx); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

