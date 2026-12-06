package task

import (
	"context"
	"time"

	"github.com/bestruirui/octopus/internal/utils/log"
	"github.com/bestruirui/octopus/internal/webdav"
)

func WebDAVBackupTask() {
	WebDAVBackupTaskWithContext(context.Background())
}

func WebDAVBackupTaskWithContext(parent context.Context) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	if err := webdav.RunBackup(ctx); err != nil {
		log.Warnf("webdav backup task failed: %v", err)
	}
}
