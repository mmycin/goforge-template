package unit_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mmycin/goforge/core/events"
)

type countingListener struct {
	count *atomic.Int64
	delay time.Duration
}

func (l *countingListener) Handle(ctx context.Context, e testEvent) error {
	if l.delay > 0 {
		time.Sleep(l.delay)
	}
	l.count.Add(1)
	return nil
}

type panicListener struct{}

func (l *panicListener) Handle(ctx context.Context, e testEvent) error {
	panic("boom")
}

func TestEvents_ConcurrentDispatchOffShutdown(t *testing.T) {
	bus := events.New(
		events.WithBufferSize(64),
		events.WithErrorHandler(func(string, error) {}),
	)

	var handled atomic.Int64
	listeners := make([]*countingListener, 8)
	for i := range listeners {
		listeners[i] = &countingListener{count: &handled}
		events.On(bus, "stress.topic", listeners[i])
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				events.Dispatch(context.Background(), bus, "stress.topic", testEvent{Msg: "ping"})
				if j == 50 && idx%2 == 0 {
					events.Off(bus, "stress.topic", listeners[idx])
				}
			}
		}(i)
	}

	// Shut down concurrently while dispatchers are still running.
	time.Sleep(5 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := bus.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	wg.Wait()
}

func TestEvents_ShutdownDrainsBufferedEvents(t *testing.T) {
	bus := events.New(events.WithBufferSize(100))
	var handled atomic.Int64
	l := &countingListener{count: &handled, delay: 2 * time.Millisecond}
	events.On(bus, "drain.topic", l)

	const total = 25
	for i := 0; i < total; i++ {
		events.Dispatch(context.Background(), bus, "drain.topic", testEvent{Msg: "item"})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := bus.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}

	if got := handled.Load(); got != total {
		t.Fatalf("expected all %d buffered events to drain before Shutdown returned, got %d", total, got)
	}
}

func TestEvents_PanicRecoveryAndTypeMismatch(t *testing.T) {
	var errCount atomic.Int64
	bus := events.New(events.WithErrorHandler(func(topic string, err error) {
		errCount.Add(1)
	}))
	defer func() { _ = bus.Shutdown(context.Background()) }()

	events.On(bus, "panic.topic", &panicListener{})
	if err := events.DispatchSync(context.Background(), bus, "panic.topic", testEvent{Msg: "boom"}); err == nil {
		t.Fatal("expected error from panicking listener in DispatchSync")
	}

	// Wrong payload type on the same topic should return an error instead of panicking.
	var okCount atomic.Int64
	events.On(bus, "mismatch.topic", &countingListener{count: &okCount})
	if err := events.DispatchSync(context.Background(), bus, "mismatch.topic", 12345); err == nil {
		t.Fatal("expected payload type mismatch error")
	}
	if okCount.Load() != 0 {
		t.Fatalf("expected listener not to run on mismatched payload")
	}
	if errCount.Load() < 2 {
		t.Fatalf("expected errorHandler to be invoked for panic and mismatch, got %d", errCount.Load())
	}
}

func TestEvents_DispatchSyncContextCancellation(t *testing.T) {
	bus := events.New()
	defer func() { _ = bus.Shutdown(context.Background()) }()

	var count atomic.Int64
	events.On(bus, "slow.topic", &countingListener{count: &count, delay: 200 * time.Millisecond})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	err := events.DispatchSync(ctx, bus, "slow.topic", testEvent{Msg: "slow"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
}

func TestEvents_DistinctInstancesCoexistSameInstanceDeduplicated(t *testing.T) {
	bus := events.New()
	defer func() { _ = bus.Shutdown(context.Background()) }()

	var c1, c2 atomic.Int64
	l1 := &countingListener{count: &c1}
	l2 := &countingListener{count: &c2}

	events.On(bus, "multi.topic", l1)
	events.On(bus, "multi.topic", l1) // duplicate of same instance -> ignored
	events.On(bus, "multi.topic", l2) // distinct instance of same type -> kept

	if got := bus.ListenerCount("multi.topic"); got != 2 {
		t.Fatalf("expected 2 distinct listener instances, got %d", got)
	}

	if err := events.DispatchSync(context.Background(), bus, "multi.topic", testEvent{Msg: "hi"}); err != nil {
		t.Fatalf("DispatchSync failed: %v", err)
	}
	if c1.Load() != 1 || c2.Load() != 1 {
		t.Fatalf("expected each instance to receive 1 event, got c1=%d c2=%d", c1.Load(), c2.Load())
	}

	events.Off(bus, "multi.topic", l1)
	if got := bus.ListenerCount("multi.topic"); got != 1 {
		t.Fatalf("expected 1 remaining listener after Off(l1), got %d", got)
	}
}
