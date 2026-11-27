//go:build !prod

package console

import (
	"fmt"
	"os"

	"ariga.io/atlas-provider-gorm/gormschema"
	"github.com/spf13/cobra"

	"github.com/mmycin/goforge/internal/services"
)

var loaderCmd = &cobra.Command{
	Use:   "loader",
	Short: "Run GORM schema loader",
	Long:  `Load and display GORM schema definitions.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLoader()
	},
}

func init() {
	rootCmd.AddCommand(loaderCmd)
}

func runLoader() error {
	models := services.Model()

	cfg, err := getConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	driver := cfg.DB.Connection
	if driver == "" {
		driver = "sqlite"
	}

	loader := gormschema.New(driver)
	stmts, err := loader.Load(models...)
	if err != nil {
		return fmt.Errorf("failed to load GORM schema: %w", err)
	}
	if _, err := fmt.Fprintln(os.Stdout, stmts); err != nil {
		return fmt.Errorf("failed to write schema output: %w", err)
	}
	return nil
}
