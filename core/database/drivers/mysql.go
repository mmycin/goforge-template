package drivers

import (
	"gorm.io/driver/mysql"

	"github.com/mmycin/goforge/core/database"
)

func init() {
	database.Register("mysql", mysql.Open)
}
