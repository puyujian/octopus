package op

import (
	"context"
	"errors"
	"testing"

	dbpkg "github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"gorm.io/gorm/clause"
)

func TestStatsSiteModelHourlySaveDBRetriesFailedBatch(t *testing.T) {
	ctx := setupSiteOpTestDB(t)
	t.Cleanup(func() {
		siteModelHourlyCacheLock.Lock()
		clear(siteModelHourlyCache)
		siteModelHourlyCacheLock.Unlock()
	})
	key := siteModelHourlyKey{Hour: 10, SiteAccountID: 1, GroupKey: "default", ModelName: "test"}
	add := func(count, lastRequestAt int64) {
		siteModelHourlyCacheLock.Lock()
		defer siteModelHourlyCacheLock.Unlock()
		row := siteModelHourlyCache[key]
		if row == nil {
			row = &model.StatsSiteModelHourly{
				Hour: key.Hour, SiteAccountID: key.SiteAccountID, GroupKey: key.GroupKey, ModelName: key.ModelName,
				Date: "20261202",
			}
			siteModelHourlyCache[key] = row
		}
		row.RequestSuccess += count
		row.LastRequestAt = max(row.LastRequestAt, lastRequestAt)
	}

	add(2, 200)
	if err := StatsSiteModelHourlySaveDB(ctx); err != nil {
		t.Fatal(err)
	}
	add(3, 120)
	failedCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := StatsSiteModelHourlySaveDB(failedCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("saving with a canceled context returned %v", err)
	}
	add(4, 150)
	if err := StatsSiteModelHourlySaveDB(ctx); err != nil {
		t.Fatal(err)
	}

	var got model.StatsSiteModelHourly
	if err := dbpkg.GetDB().WithContext(ctx).First(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.RequestSuccess != 9 || got.LastRequestAt != 200 || got.Date != "20261202" {
		t.Fatalf("incorrect hourly aggregate after retry: %+v", got)
	}
}

func TestSiteModelHourlyUpsertAssignmentsPerDialect(t *testing.T) {
	for dialect, expected := range map[string][2]string{
		"sqlite":   {"EXCLUDED.date", "MAX(stats_site_model_hourlies.last_request_at, EXCLUDED.last_request_at)"},
		"postgres": {"EXCLUDED.date", "GREATEST(stats_site_model_hourlies.last_request_at, EXCLUDED.last_request_at)"},
		"mysql":    {"VALUES(date)", "GREATEST(stats_site_model_hourlies.last_request_at, VALUES(last_request_at))"},
	} {
		t.Run(dialect, func(t *testing.T) {
			assignments := siteModelHourlyUpsertAssignments(dialect)
			for index, column := range []string{"date", "last_request_at"} {
				if got := assignments[column].(clause.Expr).SQL; got != expected[index] {
					t.Errorf("%s = %q, want %q", column, got, expected[index])
				}
			}
		})
	}
}
