package drivers

import (
	"gorm.io/driver/sqlite"

	"github.com/mmycin/goforge/core/database"
)

func init() {
	database.Register("sqlite", sqlite.Open)
}
