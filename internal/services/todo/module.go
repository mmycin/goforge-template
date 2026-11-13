package todo

import "github.com/mmycin/goforge/core/di"

// Module declares the todo service's providers, startup invokes, and GORM models.
func Module() di.Module {
	return di.Module{
		Name: "todo",
		Providers: []any{
			NewTodoService,
			NewTodoHandler,
			NewTodoRoutes,
			NewTodoDocs,
		},
		Invokes: []any{
			RegisterListeners,
		},
		Models: []any{
			&Todo{},
			&AuditLog{},
		},
	}
}

