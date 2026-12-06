package op

import (
	"testing"
	"time"

	dbpkg "github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
)

func TestStatsHourlyZeroHourPersistAndReload(t *testing.T) {
	ctx := setupSiteOpTestDB(t)
	today := time.Now().Format("20060102")

	// Simulate legacy table with AUTOINCREMENT on hour to confirm explicit hour=0 works on upgraded DBs too.
	if err := dbpkg.GetDB().WithContext(ctx).Exec(`DROP TABLE stats_hourlies`).Error; err != nil {
		t.Fatalf("drop table failed: %v", err)
	}
	if err := dbpkg.GetDB().WithContext(ctx).Exec(`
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
		t.Fatalf("recreate legacy table failed: %v", err)
	}

	statsHourlyCacheLock.Lock()
	statsHourlyCache = [24]model.StatsHourly{}
	statsHourlyCache[0] = model.StatsHourly{
		Hour: 0,
		Date: today,
		StatsMetrics: model.StatsMetrics{
			InputToken:     1234,
			OutputToken:    567,
			RequestSuccess: 3,
		},
	}
	statsHourlyCacheLock.Unlock()

	// Persist twice with updated numbers to verify ON CONFLICT(hour) updates hour=0 in place.
	if err := StatsSaveDB(ctx); err != nil {
		t.Fatalf("first StatsSaveDB failed: %v", err)
	}
	statsHourlyCacheLock.Lock()
	statsHourlyCache[0].InputToken += 100
	statsHourlyCache[0].RequestSuccess += 1
	statsHourlyCacheLock.Unlock()
	if err := StatsSaveDB(ctx); err != nil {
		t.Fatalf("second StatsSaveDB failed: %v", err)
	}

	var rows []model.StatsHourly
	if err := dbpkg.GetDB().WithContext(ctx).Find(&rows).Error; err != nil {
		t.Fatalf("query stats_hourlies failed: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected exactly 1 row for hour=0, got %d: %+v", len(rows), rows)
	}
	if rows[0].Hour != 0 || rows[0].InputToken != 1334 || rows[0].RequestSuccess != 4 {
		t.Fatalf("unexpected hour=0 row: %+v", rows[0])
	}

	// Simulate restart reload.
	statsHourlyCacheLock.Lock()
	statsHourlyCache = [24]model.StatsHourly{}
	statsHourlyCacheLock.Unlock()

	if err := statsRefreshCache(ctx); err != nil {
		t.Fatalf("statsRefreshCache failed: %v", err)
	}
	statsHourlyCacheLock.RLock()
	reloaded := statsHourlyCache[0]
	statsHourlyCacheLock.RUnlock()
	if reloaded.Date != today || reloaded.InputToken != 1334 || reloaded.RequestSuccess != 4 {
		t.Fatalf("reloaded hour=0 mismatch: %+v", reloaded)
	}
}
