package drivers

import (
	"gorm.io/driver/postgres"

	"github.com/mmycin/goforge/core/database"
)

func init() {
	database.Register("postgres", postgres.Open)
}
