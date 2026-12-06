package task

import (
	"context"
	"time"

	"github.com/bestruirui/octopus/internal/site"
	"github.com/bestruirui/octopus/internal/utils/log"
)

func SiteSyncTask() {
	SiteSyncTaskWithContext(context.Background())
}

func SiteSyncTaskWithContext(parent context.Context) {
	if parent == nil {
		parent = context.Background()
	}
	log.Debugf("site sync task started")
	startTime := time.Now()
	defer func() {
		log.Debugf("site sync task finished, update time: %s", time.Since(startTime))
	}()
	ctx, cancel := context.WithTimeout(parent, 60*time.Minute)
	defer cancel()
	site.SyncAll(ctx)
}

func SiteCheckinTask() {
	SiteCheckinTaskWithContext(context.Background())
}

func SiteCheckinTaskWithContext(parent context.Context) {
	if parent == nil {
		parent = context.Background()
	}
	log.Debugf("site checkin task started")
	startTime := time.Now()
	defer func() {
		log.Debugf("site checkin task finished, update time: %s", time.Since(startTime))
	}()
	ctx, cancel := context.WithTimeout(parent, 60*time.Minute)
	defer cancel()
	site.CheckinAll(ctx)
}
