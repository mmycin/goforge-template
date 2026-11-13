package di

import (
	"fmt"
	"reflect"
	"runtime"
	"strings"
)

// ErrorKind classifies DI container and graph validation failures.
type ErrorKind string

const (
	ErrInvalidSignature  ErrorKind = "invalid_signature"
	ErrMissingDependency ErrorKind = "missing_dependency"
	ErrCircularDep       ErrorKind = "circular_dependency"
	ErrDuplicateProvider ErrorKind = "duplicate_provider"
	ErrInitFailed        ErrorKind = "initialization_failed"
	ErrResolveFailed     ErrorKind = "resolve_failed"
)

// Error is a structured diagnostic error produced by the DI container.
type Error struct {
	Kind    ErrorKind
	Message string
	Cause   error
}

func (e *Error) Error() string {
	return e.Message
}

func (e *Error) Unwrap() error {
	return e.Cause
}

func newMissingDependencyError(depType reflect.Type, requiredBy, module string) *Error {
	return &Error{
		Kind: ErrMissingDependency,
		Message: fmt.Sprintf(
			"DI: missing dependency %s\n  Required by: %s\n  Module: %s",
			typeName(depType),
			requiredBy,
			moduleLabel(module),
		),
	}
}

func newCircularDependencyError(chain []reflect.Type) *Error {
	parts := make([]string, len(chain))
	for i, t := range chain {
		parts[i] = typeName(t)
	}
	return &Error{
		Kind: ErrCircularDep,
		Message: fmt.Sprintf(
			"DI: circular dependency detected\n  %s",
			strings.Join(parts, " -> "),
		),
	}
}

func newDuplicateProviderError(dupType reflect.Type, modA, modB string) *Error {
	return &Error{
		Kind: ErrDuplicateProvider,
		Message: fmt.Sprintf(
			"DI: duplicate provider registration\n  Type: %s\n  Modules: %s, %s",
			typeName(dupType),
			moduleLabel(modA),
			moduleLabel(modB),
		),
	}
}

func newInvalidSignatureError(kind, target, module, reason string) *Error {
	return &Error{
		Kind: ErrInvalidSignature,
		Message: fmt.Sprintf(
			"DI: invalid %s signature\n  Target: %s\n  Module: %s\n  Reason: %s",
			kind,
			target,
			moduleLabel(module),
			reason,
		),
	}
}

func newInitFailedError(module, target string, cause error) *Error {
	return &Error{
		Kind: ErrInitFailed,
		Message: fmt.Sprintf(
			"DI: initialization failed\n  Target: %s\n  Module: %s\n  Cause: %v",
			target,
			moduleLabel(module),
			cause,
		),
		Cause: cause,
	}
}

func moduleLabel(name string) string {
	if strings.TrimSpace(name) == "" {
		return "<root>"
	}
	return name
}

func typeName(t reflect.Type) string {
	if t == nil {
		return "<nil>"
	}
	return t.String()
}

func funcName(fn any) string {
	if fn == nil {
		return "<nil>"
	}
	v := reflect.ValueOf(fn)
	if v.Kind() != reflect.Func {
		return fmt.Sprintf("%T", fn)
	}
	pc := v.Pointer()
	if pc == 0 {
		return "<nil>"
	}
	f := runtime.FuncForPC(pc)
	if f == nil {
		return "<unknown>"
	}
	name := f.Name()
	// Shorten full module path while keeping package.Symbol readable (e.g. todo.NewTodoService).
	if idx := strings.LastIndex(name, "/"); idx != -1 && idx+1 < len(name) {
		name = name[idx+1:]
	}
	return name
}

