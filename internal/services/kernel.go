package services

import (
	"github.com/mmycin/goforge/core/di"
	"github.com/mmycin/goforge/internal/services/todo"
)

// Modules returns all application modules registered in the central service kernel.
func Modules() []di.Module {
	return []di.Module{
		todo.Module(),
	}
}

// Model aggregates all GORM models from registered modules for migrations.
func Model() []any {
	return di.CollectModels(Modules()...)
}
