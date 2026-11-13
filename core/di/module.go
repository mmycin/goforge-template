package di

import "reflect"

// Module declares a self-contained application or infrastructure module.
// Developers list constructors in Providers, initialization functions in Invokes,
// and GORM models in Models without importing any underlying DI framework.
type Module struct {
	Name      string
	Providers []any
	Invokes   []any
	Models    []any
	Modules   []Module
}

// CollectModels recursively aggregates all GORM model instances declared across
// modules in deterministic registration order, deduplicating by Go type.
func CollectModels(modules ...Module) []any {
	var result []any
	seen := make(map[reflect.Type]struct{})

	var walk func(mods []Module)
	walk = func(mods []Module) {
		for _, m := range mods {
			if len(m.Modules) > 0 {
				walk(m.Modules)
			}
			for _, model := range m.Models {
				if model == nil {
					continue
				}
				t := reflect.TypeOf(model)
				if _, exists := seen[t]; exists {
					continue
				}
				seen[t] = struct{}{}
				result = append(result, model)
			}
		}
	}

	walk(modules)
	return result
}

