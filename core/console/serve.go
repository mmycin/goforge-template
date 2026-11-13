package console

import (
	"os"

	"github.com/mmycin/goforge/boot"
	"github.com/mmycin/goforge/core/config"
	"github.com/mmycin/goforge/internal/services"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

var (
	serveNoTUI bool
)

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Start the API server(s)",
	Long:  `Launch the REST API server and (optionally) the gRPC server with graceful shutdown support.`,
	Run: func(cmd *cobra.Command, args []string) {
		// Route Gin's debug output through the colorized logger.
		setupGinDebugOutput()

		var dash *dashboard
		if !serveNoTUI && dashboardSupported() {
			var err error
			dash, err = startDashboard()
			if err != nil {
				dash = nil
			}
		}

		cfg, err := config.Load()
		if err != nil {
			log.Error().Err(err).Msg("Failed to load config")
			os.Exit(1)
		}

		app, err := boot.NewWithConfig(cfg, services.Modules()...)
		if err != nil {
			log.Error().Err(err).Msg("Failed to initialize application")
			os.Exit(1)
		}

		if dash != nil {
			names := make([]string, 0, len(app.Servers))
			for _, s := range app.Servers {
				names = append(names, s.Name())
			}
			if err := dash.run(cfg.App.Name, cfg.App.Version, names, app.Start); err != nil && err != errForceQuit {
				os.Exit(1)
			}
			return
		}

		if err := app.Start(); err != nil {
			log.Error().Err(err).Msg("Server failed")
			os.Exit(1)
		}
	},
}

func init() {
	serveCmd.Flags().BoolVar(&serveNoTUI, "no-tui", false, "Disable the interactive TUI dashboard and stream plain logs")
}
