package di

import "reflect"

// Binding represents an explicit registration binding a constructor's concrete
// return type to a target interface type I.
type Binding struct {
	constructor   any
	interfaceType reflect.Type
	provideSelf   bool
}

// Bind registers constructor so that its return value satisfies interface I.
// Consumers depending on I receive the singleton instance produced by constructor.
func Bind[I any](constructor any) Binding {
	return Binding{
		constructor:   constructor,
		interfaceType: reflect.TypeFor[I](),
		provideSelf:   false,
	}
}

// BindBoth registers constructor so that both interface I and the constructor's
// concrete return type resolve to the same shared singleton instance.
func BindBoth[I any](constructor any) Binding {
	return Binding{
		constructor:   constructor,
		interfaceType: reflect.TypeFor[I](),
		provideSelf:   true,
	}
}

