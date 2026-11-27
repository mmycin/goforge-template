// Package events provides a production-ready, in-process event bus for GoForge.
//
// Usage:
//
//	// register once at startup
//	events.On(bus, todo.EventTodoCreated, &todo.AuditOnCreated{DB: db})
//
//	// fire from a service
//	events.Dispatch(ctx, bus, todo.EventTodoCreated, TodoCreated{ID: t.ID, Title: t.Title})
package events

import (
	"context"
	"fmt"
	"reflect"
	"sync"

	"github.com/rs/zerolog/log"
)

// subscription holds the channel and goroutine for a single registered listener.
// It is type-erased at this layer; the generic On/Dispatch functions handle typing.
type subscription struct {
	topic       string
	listenerKey string
	ch          chan envelope
	wg          *sync.WaitGroup // points to the bus-level WaitGroup
	closed      bool
}

// envelope carries a single event delivery to a subscriber goroutine.
type envelope struct {
	ctx     context.Context
	payload any
	// done is non-nil only for DispatchSync deliveries.
	// The subscriber sends the handler result after returning.
	done chan error
}

// EventBus is the central event dispatcher.
// Create one with New() and inject it wherever events need to be fired.
// Register listeners with On() before calling Dispatch().
type EventBus struct {
	mu           sync.RWMutex
	subs         map[string][]*subscription
	wg           sync.WaitGroup // tracks all in-flight handler calls
	bufferSize   int
	errorHandler func(topic string, err error)
	closed       bool
}

// New creates a ready-to-use EventBus.
func New(opts ...Option) *EventBus {
	b := &EventBus{
		subs:       make(map[string][]*subscription),
		bufferSize: 100,
		errorHandler: func(topic string, err error) {
			log.Error().Str("topic", topic).Err(err).Msg("event listener error")
		},
	}
	for _, o := range opts {
		o(b)
	}
	return b
}

// on is the unexported core of On[T]. It registers a type-erased handler function
// for the given topic and starts its dedicated goroutine, preventing duplicate
// registrations of the same listenerKey on the same topic.
func (b *EventBus) on(topic, listenerKey string, handle func(context.Context, any) error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return
	}

	if listenerKey != "" {
		for _, existing := range b.subs[topic] {
			if existing.listenerKey == listenerKey {
				return
			}
		}
	}

	sub := &subscription{
		topic:       topic,
		listenerKey: listenerKey,
		ch:          make(chan envelope, b.bufferSize),
		wg:          &b.wg,
	}

	b.subs[topic] = append(b.subs[topic], sub)

	// Each subscriber drains its channel until closed by Off or Shutdown.
	go func() {
		for env := range sub.ch {
			err := b.invokeSafe(topic, handle, env.ctx, env.payload)
			if err != nil && b.errorHandler != nil {
				b.errorHandler(topic, err)
			}
			// Signal DispatchSync waiters if this was a sync delivery.
			if env.done != nil {
				env.done <- err
			}
			b.wg.Done()
		}
	}()
}

func (b *EventBus) invokeSafe(topic string, handle func(context.Context, any) error, ctx context.Context, payload any) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("events: listener panic on topic %q: %v", topic, r)
		}
	}()
	return handle(ctx, payload)
}

// off removes any subscription matching topic and listenerKey.
func (b *EventBus) off(topic, listenerKey string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	subs := b.subs[topic]
	if len(subs) == 0 {
		return
	}

	remaining := make([]*subscription, 0, len(subs))
	for _, sub := range subs {
		if sub.listenerKey == listenerKey {
			if !sub.closed {
				sub.closed = true
				close(sub.ch)
			}
			continue
		}
		remaining = append(remaining, sub)
	}
	if len(remaining) == 0 {
		delete(b.subs, topic)
	} else {
		b.subs[topic] = remaining
	}
}

// ListenerCount returns the number of active listeners registered for topic.
func (b *EventBus) ListenerCount(topic string) int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs[topic])
}

// Shutdown stops accepting new events and waits for all in-flight listener
// goroutines to finish draining, or until ctx is canceled.
//
// Called by boot/kernel.go during graceful shutdown. The user never calls this.
func (b *EventBus) Shutdown(ctx context.Context) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	// Close all subscriber channels — their goroutines will drain and exit.
	for _, subs := range b.subs {
		for _, sub := range subs {
			if !sub.closed {
				sub.closed = true
				close(sub.ch)
			}
		}
	}
	b.subs = make(map[string][]*subscription)
	b.mu.Unlock()

	done := make(chan struct{})
	go func() {
		b.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("events: shutdown timed out: %w", ctx.Err())
	}
}

func listenerIdentity[T any](listener Listener[T]) string {
	t := reflect.TypeOf(listener)
	if t == nil {
		return ""
	}
	v := reflect.ValueOf(listener)
	switch v.Kind() {
	case reflect.Pointer, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan:
		return fmt.Sprintf("%s@%x", t.String(), v.Pointer())
	default:
		return t.String()
	}
}

// On registers listener for the given topic.
// Duplicate registrations of the same listener instance on the same topic are ignored.
// T must match the event type passed to Dispatch for this topic.
func On[T any](bus *EventBus, topic string, listener Listener[T]) {
	if bus == nil || listener == nil {
		return
	}
	bus.on(topic, listenerIdentity(listener), func(ctx context.Context, payload any) error {
		typed, ok := payload.(T)
		if !ok {
			return fmt.Errorf("events: payload type mismatch on topic %q: expected %T, got %T", topic, *new(T), payload)
		}
		return listener.Handle(ctx, typed)
	})
}

// Off unregisters listener from the given topic and stops its subscriber goroutine.
func Off[T any](bus *EventBus, topic string, listener Listener[T]) {
	if bus == nil || listener == nil {
		return
	}
	bus.off(topic, listenerIdentity(listener))
}
