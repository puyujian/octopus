package migrate

import (
	"testing"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestMigrateStatsHourlyCleanupIdempotent(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	// Simulate legacy schema where hour had AUTOINCREMENT and accumulated garbage rows > 23.
	if err := db.Exec(`
		CREATE TABLE stats_hourlies (
			hour integer PRIMARY KEY AUTOINCREMENT,
			date text NOT NULL,
			input_token integer,
			output_token integer,
			input_cost real,
			output_cost real,
			wait_time integer,
			request_success integer,
			request_failed integer
		)
	`).Error; err != nil {
		t.Fatalf("create legacy table failed: %v", err)
	}
	if err := db.Exec(`
		INSERT INTO stats_hourlies (hour, date, input_token, request_success) VALUES
		(0, '20261207', 100, 1),
		(5, '20261207', 200, 2),
		(23, '20261207', 300, 3),
		(24, '20261206', 999, 9),
		(6372, '20261206', 999, 9),
		(-1, '20261206', 999, 9)
	`).Error; err != nil {
		t.Fatalf("seed rows failed: %v", err)
	}

	// Run twice to verify idempotency.
	for i := 0; i < 2; i++ {
		if err := migrateStatsHourlyCleanup(db); err != nil {
			t.Fatalf("migration run %d failed: %v", i+1, err)
		}
	}

	var rows []model.StatsHourly
	if err := db.Order("hour ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query stats_hourlies failed: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("got %d rows, want 3: %+v", len(rows), rows)
	}
	if rows[0].Hour != 0 || rows[1].Hour != 5 || rows[2].Hour != 23 {
		t.Fatalf("unexpected surviving hours: %+v", rows)
	}
}
