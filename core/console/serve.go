package console

import (
	"errors"
	"fmt"

	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"

	"github.com/mmycin/goforge/boot"
	"github.com/mmycin/goforge/core/config"
	"github.com/mmycin/goforge/internal/services"
)

var (
	serveNoTUI bool
)

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Start the API server(s)",
	Long:  `Launch the REST API server and (optionally) the gRPC server with graceful shutdown support.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		// Route Gin's debug output through the colorized logger.
		setupGinDebugOutput()

		cfg := loadedCfg
		if cfg == nil {
			var err error
			cfg, err = config.Load()
			if err != nil {
				return fmt.Errorf("failed to load config: %w", err)
			}
		}
		if err := cfg.ValidateForServe(); err != nil {
			return err
		}

		var dash *dashboard
		if !serveNoTUI && dashboardSupported() {
			var err error
			dash, err = startDashboard()
			if err != nil {
				dash = nil
			}
		}

		app, err := boot.NewWithConfig(cfg, services.Modules()...)
		if err != nil {
			if dash != nil {
				dash.close(nil)
			}
			log.Error().Err(err).Msg("Failed to initialize application")
			return fmt.Errorf("failed to initialize application: %w", err)
		}

		if dash != nil {
			names := make([]string, 0, len(app.Servers))
			for _, s := range app.Servers {
				names = append(names, s.Name())
			}
			if err := dash.run(cfg.App.Name, cfg.App.Version, names, app.Start); err != nil && !errors.Is(err, errForceQuit) {
				return err
			}
			return nil
		}

		if err := app.Start(); err != nil {
			log.Error().Err(err).Msg("Server failed")
			return err
		}
		return nil
	},
}

func init() {
	serveCmd.Flags().BoolVar(&serveNoTUI, "no-tui", false, "Disable the interactive TUI dashboard and stream plain logs")
}
