package console

import (
	"fmt"
	"os"
	"os/exec"

	"github.com/mmycin/goforge/core/config"
	"github.com/mmycin/goforge/core/database"
	"github.com/mmycin/goforge/internal/database/seeders"
	"github.com/mmycin/goforge/internal/services"
	"github.com/spf13/cobra"
)

// atlasConfig is the Atlas --config URI.
// Atlas requires the file:// scheme regardless of OS.
const atlasConfig = "file://core/database/atlas.hcl"

// sqlcConfig is the path to the sqlc config file relative to the project root.
const sqlcConfig = "core/database/sqlc.yaml"

var seedClass string

var migrateCmd = &cobra.Command{
	Use:   "migrate",
	Short: "Run database migrations",
	Long:  `Execute migrations to synchronize database schema with models.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runMigrate()
	},
}

var seedCmd = &cobra.Command{
	Use:   "db:seed",
	Short: "Run database seeders",
	Long:  `Execute registered database seeders (defaults to DatabaseSeeder).`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runSeed(seedClass)
	},
}

func init() {
	rootCmd.AddCommand(migrateCmd)
	seedCmd.Flags().StringVar(&seedClass, "class", "DatabaseSeeder", "Name of the seeder class to execute")
	rootCmd.AddCommand(seedCmd)
}

func getConfig() (*config.AllConfig, error) {
	if loadedCfg != nil {
		return loadedCfg, nil
	}
	return config.Load()
}

func runMigrate() error {
	cfg, err := getConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	migrator := cfg.DB.Migrator
	if migrator == "" {
		migrator = "atlas"
	}
	fmt.Println("→ Detected migrator:", migrator)

	if migrator == "gorm" {
		fmt.Println("→ Starting GORM AutoMigrate...")

		db, err := database.Connect(cfg.DB)
		if err != nil {
			return fmt.Errorf("database connection failed: %w", err)
		}
		defer db.Close()

		gormDB, err := db.GetGorm()
		if err != nil {
			return err
		}

		models := services.Model()
		if err := gormDB.AutoMigrate(models...); err != nil {
			return fmt.Errorf("AutoMigrate failed: %w", err)
		}
		fmt.Println("✓ Database migration completed successfully")
		return nil
	}

	fmt.Println("→ Running Atlas migrate apply...")

	atlasEnv := os.Environ()
	atlasEnv = append(atlasEnv, "DB_CONNECTION="+cfg.DB.Connection)
	atlasEnv = append(atlasEnv, "DB_NAME="+cfg.DB.Name)
	atlasEnv = append(atlasEnv, "DB_USERNAME="+cfg.DB.Username)
	atlasEnv = append(atlasEnv, "DB_PASSWORD="+cfg.DB.Password)
	atlasEnv = append(atlasEnv, "DB_HOST="+cfg.DB.Host)
	atlasEnv = append(atlasEnv, "DB_PORT="+fmt.Sprintf("%d", cfg.DB.Port))
	atlasEnv = append(atlasEnv, "DB_DEV_NAME="+cfg.DB.DevName)

	// --config points Atlas at core/database/atlas.hcl.
	// All paths inside that file are still relative to CWD (the project root).
	cmd := exec.Command("atlas", "migrate", "apply",
		"--env", "gorm",
		"--config", atlasConfig,
	)
	cmd.Env = atlasEnv
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("atlas migrate apply failed: %w", err)
	}
	fmt.Println("✓ Atlas migration completed successfully")
	return nil
}

func runSeed(className string) error {
	seeders.RegisterAll()

	seeder, ok := database.ResolveSeeder(className)
	if !ok {
		return fmt.Errorf("seeder %q not found (available: %v)", className, database.AllSeederNames())
	}

	cfg, err := getConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	db, err := database.Connect(cfg.DB)
	if err != nil {
		return fmt.Errorf("database connection failed: %w", err)
	}
	defer db.Close()

	gormDB, err := db.GetGorm()
	if err != nil {
		return err
	}

	if err := seeder.Run(gormDB); err != nil {
		return fmt.Errorf("seeder %q failed: %w", className, err)
	}
	fmt.Printf("✓ Seeder %q completed successfully\n", className)
	return nil
}
