package console

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/mmycin/goforge/core/config"
)

var loadedCfg *config.AllConfig

var rootCmd = &cobra.Command{
	Use:   "goforge",
	Short: "GoForge - A powerful Go application framework",
	Long: `GoForge is a comprehensive Go application framework that provides
tools for database migrations, code generation, and service scaffolding.`,
	SilenceUsage: true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := config.Load()
		if err != nil {
			return fmt.Errorf("error loading configuration: %w", err)
		}
		if err := cfg.Validate(); err != nil {
			return err
		}
		loadedCfg = cfg
		initLogger(cfg.Log)
		return nil
	},
	PersistentPostRun: func(cmd *cobra.Command, args []string) {
		closeLogger()
	},
}

// Execute runs the root command.
func Execute() error {
	return rootCmd.Execute()
}

func init() {
	rootCmd.AddCommand(serveCmd)
	// Default command: running the binary with no args starts the server.
	rootCmd.RunE = serveCmd.RunE
}
