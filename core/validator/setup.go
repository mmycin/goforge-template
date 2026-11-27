// Package validator wraps go-playground/validator/v10 and produces
// standardized, user-friendly validation error responses that fit the
// AppError shape from core/errors.
package validator

import (
	"reflect"
	"strings"
	"sync"

	"github.com/go-playground/locales/en"
	ut "github.com/go-playground/universal-translator"
	"github.com/go-playground/validator/v10"
	enTranslations "github.com/go-playground/validator/v10/translations/en"
)

var (
	once     sync.Once
	validate *validator.Validate
	trans    ut.Translator
)

// init configures the validator with English translations and JSON tag names.
// Runs exactly once on package import.
func init() {
	once.Do(func() {
		enLocale := en.New()
		uni := ut.New(enLocale, enLocale)
		trans, _ = uni.GetTranslator("en")

		// Create a dedicated validator using the standard "validate" struct tag
		// (Gin's binding engine uses "binding" tags, which would ignore "validate").
		validate = validator.New()

		_ = enTranslations.RegisterDefaultTranslations(validate, trans)

		// Use json tags (without options like ,omitempty) in error messages,
		// falling back to the Go struct field name when no json tag is set.
		validate.RegisterTagNameFunc(func(fld reflect.StructField) string {
			name := strings.SplitN(fld.Tag.Get("json"), ",", 2)[0]
			if name == "-" {
				return ""
			}
			if name == "" {
				return fld.Name
			}
			return name
		})
	})
}
