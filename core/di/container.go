package di

import (
	"context"
	"fmt"
	"reflect"
	"sync"

	"go.uber.org/fx"
)

// Option configures a Container during construction.
type Option func(*Container)

// WithModules registers one or more application modules with the container.
func WithModules(modules ...Module) Option {
	return func(c *Container) {
		c.modules = append(c.modules, modules...)
	}
}

// WithProviders registers top-level providers outside of a named module.
func WithProviders(providers ...any) Option {
	return func(c *Container) {
		c.extraProviders = append(c.extraProviders, providers...)
	}
}

// WithInvokes registers top-level invoke functions outside of a named module.
func WithInvokes(invokes ...any) Option {
	return func(c *Container) {
		c.extraInvokes = append(c.extraInvokes, invokes...)
	}
}

// AutoCollect instructs the container to collect every provided singleton whose
// type implements interface I in deterministic module and provider order.
func AutoCollect[I any]() Option {
	t := reflect.TypeFor[I]()
	return func(c *Container) {
		if t == nil || t.Kind() != reflect.Interface {
			c.optionErr = newInvalidSignatureError(
				"auto-collector",
				typeName(t),
				"core",
				"AutoCollect type parameter must be an interface",
			)
			return
		}
		for _, existing := range c.collectTypes {
			if existing == t {
				return
			}
		}
		c.collectTypes = append(c.collectTypes, t)
	}
}

// Container owns the dependency graph, singleton instances, auto-collected
// interface slices, and application lifecycle hooks.
type Container struct {
	modules        []Module
	extraProviders []any
	extraInvokes   []any
	collectTypes   []reflect.Type
	optionErr      error

	mu        sync.RWMutex
	built     bool
	lifecycle *lifecycleManager
	instances map[reflect.Type]any
	collected map[reflect.Type][]any
	models    []any
	fxApp     *fx.App
}

// New creates a new unbuilt DI Container configured with the given options.
func New(opts ...Option) *Container {
	c := &Container{
		lifecycle: newLifecycleManager(),
		instances: make(map[reflect.Type]any),
		collected: make(map[reflect.Type][]any),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	c.models = CollectModels(c.modules...)
	return c
}

// Validate checks all provider/invoke signatures, duplicate registrations,
// missing dependencies, and circular dependencies without executing constructors.
func (c *Container) Validate() error {
	if c.optionErr != nil {
		return c.optionErr
	}
	_, err := flattenAndValidate(c.modules, c.extraProviders, c.extraInvokes)
	return err
}

// Build validates the dependency graph, resolves and instantiates all module
// singletons via Uber Fx, runs auto-collectors, and executes module Invokes.
// If any constructor or invoke fails, any OnStop hooks already registered by
// earlier components are executed to prevent resource leaks.
func (c *Container) Build() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.built {
		return nil
	}
	if c.optionErr != nil {
		return c.optionErr
	}

	graph, err := flattenAndValidate(c.modules, c.extraProviders, c.extraInvokes)
	if err != nil {
		return err
	}

	// Reset runtime state before building.
	c.instances = make(map[reflect.Type]any)
	c.collected = make(map[reflect.Type][]any)
	for _, ct := range c.collectTypes {
		c.collected[ct] = nil
	}

	var fxOpts []fx.Option
	fxOpts = append(fxOpts, fx.NopLogger)

	// Provide the GoForge Lifecycle interface backed by c.lifecycle.
	fxOpts = append(fxOpts, fx.Supply(
		fx.Annotate(c.lifecycle, fx.As(new(Lifecycle))),
	))

	// Track the first runtime constructor or invoke error with GoForge module context.
	var firstRuntimeErr error
	recordErr := func(moduleName, target string, err error) {
		if err != nil && firstRuntimeErr == nil {
			firstRuntimeErr = newInitFailedError(moduleName, target, err)
		}
	}

	// 1. Register every provider with Fx.
	for _, p := range graph.providers {
		wrappedFn := wrapProviderForDiagnostics(p, recordErr)
		if p.interfaceOut != nil {
			var annotations []fx.Annotation
			annotations = append(annotations, fx.As(reflect.New(p.interfaceOut).Interface()))
			if p.provideSelf {
				annotations = append(annotations, fx.As(fx.Self()))
			}
			fxOpts = append(fxOpts, fx.Provide(fx.Annotate(wrappedFn, annotations...)))
		} else {
			fxOpts = append(fxOpts, fx.Provide(wrappedFn))
		}
	}

	// 2. Materialize singletons and auto-collectors in deterministic (Module, Provider) order.
	for _, p := range graph.providers {
		collectedForProvider := make(map[reflect.Type]bool)
		for _, pt := range p.providesTypes {
			targetType := pt
			materializeFn := reflect.MakeFunc(
				reflect.FuncOf([]reflect.Type{targetType}, nil, false),
				func(args []reflect.Value) []reflect.Value {
					val := args[0].Interface()
					c.instances[targetType] = val
					for _, ct := range c.collectTypes {
						if !collectedForProvider[ct] && targetType.Implements(ct) {
							collectedForProvider[ct] = true
							c.collected[ct] = append(c.collected[ct], val)
						}
					}
					return nil
				},
			).Interface()
			fxOpts = append(fxOpts, fx.Invoke(materializeFn))
		}
	}

	// 3. Execute module and root Invokes after singletons are constructed and collected,
	//    ensuring listeners and initializers run before servers start.
	for _, inv := range graph.invokes {
		wrappedInv := wrapInvokeForDiagnostics(inv, recordErr)
		fxOpts = append(fxOpts, fx.Invoke(wrappedInv))
	}

	app := fx.New(fxOpts...)
	if err := app.Err(); err != nil {
		// Clean up any resources already created by earlier constructors/invokes.
		_ = c.lifecycle.stopAll(context.Background())
		if firstRuntimeErr != nil {
			return firstRuntimeErr
		}
		return &Error{
			Kind:    ErrInitFailed,
			Message: fmt.Sprintf("DI: initialization failed: %v", err),
			Cause:   err,
		}
	}

	c.instances[lifecycleType] = c.lifecycle
	c.fxApp = app
	c.built = true
	return nil
}

// Start runs all registered OnStart lifecycle hooks in registration order.
func (c *Container) Start(ctx context.Context) error {
	c.mu.RLock()
	built := c.built
	c.mu.RUnlock()

	if !built {
		if err := c.Build(); err != nil {
			return err
		}
	}
	return c.lifecycle.start(ctx)
}

// Stop runs all registered OnStop lifecycle hooks in reverse (LIFO) order.
func (c *Container) Stop(ctx context.Context) error {
	return c.lifecycle.stopAll(ctx)
}

// Models returns all GORM model instances aggregated across registered modules.
func (c *Container) Models() []any {
	out := make([]any, len(c.models))
	copy(out, c.models)
	return out
}

// Resolve retrieves a built singleton instance of type T from the container.
func Resolve[T any](c *Container) (T, error) {
	var zero T
	if c == nil {
		return zero, &Error{Kind: ErrResolveFailed, Message: "DI: container is nil"}
	}

	c.mu.RLock()
	defer c.mu.RUnlock()

	if !c.built {
		return zero, &Error{Kind: ErrResolveFailed, Message: "DI: container has not been built"}
	}

	targetType := reflect.TypeFor[T]()
	if v, ok := c.instances[targetType]; ok {
		if typed, ok := v.(T); ok {
			return typed, nil
		}
	}

	return zero, &Error{
		Kind:    ErrResolveFailed,
		Message: fmt.Sprintf("DI: type %s is not registered in container", typeName(targetType)),
	}
}

// Collect returns all singleton instances registered in the container that implement
// interface I, in deterministic module and provider declaration order.
func Collect[I any](c *Container) []I {
	if c == nil {
		return nil
	}

	c.mu.RLock()
	defer c.mu.RUnlock()

	targetType := reflect.TypeFor[I]()
	raw := c.collected[targetType]
	if len(raw) == 0 {
		return nil
	}

	out := make([]I, 0, len(raw))
	for _, item := range raw {
		if typed, ok := item.(I); ok {
			out = append(out, typed)
		}
	}
	return out
}

func wrapProviderForDiagnostics(p providerEntry, recordErr func(string, string, error)) any {
	origVal := reflect.ValueOf(p.fn)
	return reflect.MakeFunc(p.fnType, func(args []reflect.Value) []reflect.Value {
		results := origVal.Call(args)
		if p.returnsError && len(results) == 2 && !results[1].IsNil() {
			if err, ok := results[1].Interface().(error); ok && err != nil {
				recordErr(p.moduleName, p.fnName, err)
			}
		}
		return results
	}).Interface()
}

func wrapInvokeForDiagnostics(inv invokeEntry, recordErr func(string, string, error)) any {
	origVal := reflect.ValueOf(inv.fn)
	return reflect.MakeFunc(inv.fnType, func(args []reflect.Value) []reflect.Value {
		results := origVal.Call(args)
		if inv.returnsError && len(results) == 1 && !results[0].IsNil() {
			if err, ok := results[0].Interface().(error); ok && err != nil {
				recordErr(inv.moduleName, inv.fnName, err)
			}
		}
		return results
	}).Interface()
}
