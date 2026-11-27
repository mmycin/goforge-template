package drivers

import (
	"gorm.io/driver/sqlserver"

	"github.com/mmycin/goforge/core/database"
)

func init() {
	database.Register("sqlserver", sqlserver.Open)
}
