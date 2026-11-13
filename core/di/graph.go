package di

import (
	"fmt"
	"reflect"
)

var (
	errorType     = reflect.TypeFor[error]()
	lifecycleType = reflect.TypeFor[Lifecycle]()
)

type providerEntry struct {
	moduleName    string
	fn            any
	fnName        string
	fnType        reflect.Type
	inTypes       []reflect.Type
	concreteOut   reflect.Type
	interfaceOut  reflect.Type
	provideSelf   bool
	providesTypes []reflect.Type
	returnsError  bool
}

type invokeEntry struct {
	moduleName   string
	fn           any
	fnName       string
	fnType       reflect.Type
	inTypes      []reflect.Type
	returnsError bool
}

type compiledGraph struct {
	providers  []providerEntry
	invokes    []invokeEntry
	providedBy map[reflect.Type]providerEntry
}

func flattenAndValidate(modules []Module, extraProviders []any, extraInvokes []any) (*compiledGraph, error) {
	graph := &compiledGraph{
		providedBy: make(map[reflect.Type]providerEntry),
	}

	// Register container-managed built-ins.
	graph.providedBy[lifecycleType] = providerEntry{
		moduleName:    "core",
		fnName:        "di.Lifecycle",
		providesTypes: []reflect.Type{lifecycleType},
	}

	var walkModules func(mods []Module) error
	walkModules = func(mods []Module) error {
		for _, m := range mods {
			if len(m.Modules) > 0 {
				if err := walkModules(m.Modules); err != nil {
					return err
				}
			}
			for _, p := range m.Providers {
				if err := graph.addProvider(m.Name, p); err != nil {
					return err
				}
			}
			for _, inv := range m.Invokes {
				if err := graph.addInvoke(m.Name, inv); err != nil {
					return err
				}
			}
		}
		return nil
	}

	if err := walkModules(modules); err != nil {
		return nil, err
	}

	for _, p := range extraProviders {
		if err := graph.addProvider("root", p); err != nil {
			return nil, err
		}
	}
	for _, inv := range extraInvokes {
		if err := graph.addInvoke("root", inv); err != nil {
			return nil, err
		}
	}

	if err := graph.checkMissingDependencies(); err != nil {
		return nil, err
	}
	if err := graph.checkCircularDependencies(); err != nil {
		return nil, err
	}

	return graph, nil
}

func (g *compiledGraph) addProvider(moduleName string, raw any) error {
	if raw == nil {
		return newInvalidSignatureError("provider", "<nil>", moduleName, "provider cannot be nil")
	}

	var (
		fn          = raw
		ifaceType   reflect.Type
		provideSelf = true
		isBinding   bool
	)

	if b, ok := raw.(Binding); ok {
		isBinding = true
		fn = b.constructor
		ifaceType = b.interfaceType
		provideSelf = b.provideSelf
		if fn == nil {
			return newInvalidSignatureError("provider", "<nil>", moduleName, "binding constructor cannot be nil")
		}
		if ifaceType == nil || ifaceType.Kind() != reflect.Interface {
			return newInvalidSignatureError(
				"provider",
				funcName(fn),
				moduleName,
				fmt.Sprintf("Bind target %s must be an interface", typeName(ifaceType)),
			)
		}
	}

	t := reflect.TypeOf(fn)
	name := funcName(fn)
	if t == nil || t.Kind() != reflect.Func {
		return newInvalidSignatureError("provider", name, moduleName, fmt.Sprintf("expected constructor function, got %T", fn))
	}
	if t.IsVariadic() {
		return newInvalidSignatureError("provider", name, moduleName, "variadic constructors are not supported")
	}

	numOut := t.NumOut()
	if numOut < 1 || numOut > 2 {
		return newInvalidSignatureError(
			"provider",
			name,
			moduleName,
			fmt.Sprintf("provider must return 1 value or (T, error), got %d return values", numOut),
		)
	}

	outType := t.Out(0)
	if outType == errorType {
		return newInvalidSignatureError("provider", name, moduleName, "first return value cannot be error")
	}

	returnsErr := false
	if numOut == 2 {
		if t.Out(1) != errorType {
			return newInvalidSignatureError(
				"provider",
				name,
				moduleName,
				fmt.Sprintf("second return value must be error, got %s", typeName(t.Out(1))),
			)
		}
		returnsErr = true
	}

	var providesTypes []reflect.Type
	if isBinding {
		if !outType.Implements(ifaceType) {
			return newInvalidSignatureError(
				"provider",
				name,
				moduleName,
				fmt.Sprintf("%s does not implement interface %s", typeName(outType), typeName(ifaceType)),
			)
		}
		providesTypes = append(providesTypes, ifaceType)
		if provideSelf {
			providesTypes = append(providesTypes, outType)
		}
	} else {
		providesTypes = append(providesTypes, outType)
	}

	inTypes := make([]reflect.Type, t.NumIn())
	for i := 0; i < t.NumIn(); i++ {
		inTypes[i] = t.In(i)
	}

	entry := providerEntry{
		moduleName:    moduleName,
		fn:            fn,
		fnName:        name,
		fnType:        t,
		inTypes:       inTypes,
		concreteOut:   outType,
		interfaceOut:  ifaceType,
		provideSelf:   provideSelf,
		providesTypes: providesTypes,
		returnsError:  returnsErr,
	}

	for _, pt := range providesTypes {
		if prev, exists := g.providedBy[pt]; exists {
			return newDuplicateProviderError(pt, prev.moduleName, moduleName)
		}
		g.providedBy[pt] = entry
	}

	g.providers = append(g.providers, entry)
	return nil
}

func (g *compiledGraph) addInvoke(moduleName string, fn any) error {
	if fn == nil {
		return newInvalidSignatureError("invoke", "<nil>", moduleName, "invoke function cannot be nil")
	}
	t := reflect.TypeOf(fn)
	name := funcName(fn)
	if t == nil || t.Kind() != reflect.Func {
		return newInvalidSignatureError("invoke", name, moduleName, fmt.Sprintf("expected function, got %T", fn))
	}
	if t.IsVariadic() {
		return newInvalidSignatureError("invoke", name, moduleName, "variadic invoke functions are not supported")
	}

	numOut := t.NumOut()
	if numOut > 1 {
		return newInvalidSignatureError(
			"invoke",
			name,
			moduleName,
			fmt.Sprintf("invoke function must return nothing or error, got %d return values", numOut),
		)
	}
	returnsErr := false
	if numOut == 1 {
		if t.Out(0) != errorType {
			return newInvalidSignatureError(
				"invoke",
				name,
				moduleName,
				fmt.Sprintf("invoke return value must be error, got %s", typeName(t.Out(0))),
			)
		}
		returnsErr = true
	}

	inTypes := make([]reflect.Type, t.NumIn())
	for i := 0; i < t.NumIn(); i++ {
		inTypes[i] = t.In(i)
	}

	g.invokes = append(g.invokes, invokeEntry{
		moduleName:   moduleName,
		fn:           fn,
		fnName:       name,
		fnType:       t,
		inTypes:      inTypes,
		returnsError: returnsErr,
	})
	return nil
}

func (g *compiledGraph) checkMissingDependencies() error {
	for _, p := range g.providers {
		for _, dep := range p.inTypes {
			if _, ok := g.providedBy[dep]; !ok {
				return newMissingDependencyError(dep, p.fnName, p.moduleName)
			}
		}
	}
	for _, inv := range g.invokes {
		for _, dep := range inv.inTypes {
			if _, ok := g.providedBy[dep]; !ok {
				return newMissingDependencyError(dep, inv.fnName, inv.moduleName)
			}
		}
	}
	return nil
}

func (g *compiledGraph) checkCircularDependencies() error {
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)

	state := make(map[reflect.Type]int, len(g.providedBy))
	var stack []reflect.Type

	var dfs func(t reflect.Type) error
	dfs = func(t reflect.Type) error {
		switch state[t] {
		case visiting:
			// Slice stack starting from the repeated type to build a minimal cycle trace.
			start := 0
			for i, s := range stack {
				if s == t {
					start = i
					break
				}
			}
			chain := append([]reflect.Type{}, stack[start:]...)
			chain = append(chain, t)
			return newCircularDependencyError(chain)
		case visited:
			return nil
		}

		state[t] = visiting
		stack = append(stack, t)

		if p, ok := g.providedBy[t]; ok {
			for _, dep := range p.inTypes {
				if err := dfs(dep); err != nil {
					return err
				}
			}
		}

		stack = stack[:len(stack)-1]
		state[t] = visited
		return nil
	}

	// Walk in deterministic provider declaration order.
	for _, p := range g.providers {
		for _, pt := range p.providesTypes {
			if state[pt] == unvisited {
				if err := dfs(pt); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

