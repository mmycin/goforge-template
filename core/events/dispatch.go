package events

import (
	"context"
	"errors"
)

var errSubscriberChannelFull = errors.New("events: subscriber channel full, event dropped")

// Dispatch delivers event to all listeners registered for topic.
// Returns immediately — listeners run concurrently in their own goroutines.
// Listener errors are routed to the bus error handler (default: zerolog).
//
// Use this for fire-and-forget side effects (audit logs, notifications, etc.).
func Dispatch[T any](ctx context.Context, bus *EventBus, topic string, event T) {
	if bus == nil {
		return
	}

	var dropped int

	// Hold RLock across non-blocking sends so Off/Shutdown cannot close sub.ch mid-send.
	bus.mu.RLock()
	if bus.closed {
		bus.mu.RUnlock()
		return
	}
	subs := bus.subs[topic]
	for _, sub := range subs {
		if sub.closed {
			continue
		}
		env := envelope{
			ctx:     ctx,
			payload: event,
		}
		bus.wg.Add(1)
		select {
		case sub.ch <- env:
		default:
			bus.wg.Done()
			dropped++
		}
	}
	errHandler := bus.errorHandler
	bus.mu.RUnlock()

	if errHandler != nil {
		for i := 0; i < dropped; i++ {
			errHandler(topic, errSubscriberChannelFull)
		}
	}
}

// DispatchSync delivers event and blocks until all listeners have returned
// or ctx is cancelled. Returns a combined error if any listener failed.
//
// Use this when side-effects must complete before the caller continues —
// e.g. inside a DB transaction, or in tests.
func DispatchSync[T any](ctx context.Context, bus *EventBus, topic string, event T) error {
	if bus == nil {
		return nil
	}

	var (
		doneChans []chan error
		dropped   int
	)

	bus.mu.RLock()
	if bus.closed {
		bus.mu.RUnlock()
		return errors.New("events: bus is shut down")
	}
	subs := bus.subs[topic]
	if len(subs) > 0 {
		doneChans = make([]chan error, 0, len(subs))
		for _, sub := range subs {
			if sub.closed {
				continue
			}
			done := make(chan error, 1)
			env := envelope{
				ctx:     ctx,
				payload: event,
				done:    done,
			}
			bus.wg.Add(1)
			select {
			case sub.ch <- env:
				doneChans = append(doneChans, done)
			default:
				bus.wg.Done()
				dropped++
				done <- errSubscriberChannelFull
				doneChans = append(doneChans, done)
			}
		}
	}
	errHandler := bus.errorHandler
	bus.mu.RUnlock()

	if errHandler != nil {
		for i := 0; i < dropped; i++ {
			errHandler(topic, errSubscriberChannelFull)
		}
	}

	if len(doneChans) == 0 {
		return nil
	}

	var errs []error
	for _, ch := range doneChans {
		select {
		case err := <-ch:
			if err != nil {
				errs = append(errs, err)
			}
		case <-ctx.Done():
			errs = append(errs, ctx.Err())
			return errors.Join(errs...)
		}
	}

	return errors.Join(errs...)
}
