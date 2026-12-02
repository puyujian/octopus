package op

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/utils/snowflake"
)

var ErrRelayCanceledByAdmin = errors.New("request canceled by administrator")

type activeRelayLog struct {
	log       model.RelayLog
	startedAt time.Time
	cancel    context.CancelCauseFunc
	chars     atomic.Int64
}

var activeRelayLogs = make(map[int64]*activeRelayLog)
var activeRelayLogsLock sync.Mutex

func RelayLogBegin(ctx context.Context, log model.RelayLog, startedAt time.Time) (context.Context, int64, *atomic.Int64, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	log.ID = snowflake.GenerateID()
	log.Pending = true
	active := &activeRelayLog{log: log, startedAt: startedAt, cancel: cancel}
	activeRelayLogsLock.Lock()
	activeRelayLogs[log.ID] = active
	activeRelayLogsLock.Unlock()
	return ctx, log.ID, &active.chars, func() {
		relayLogEnd(log.ID)
		cancel(nil)
	}
}

func RelayLogProgress(id int64, attempts []model.ChannelAttempt) {
	activeRelayLogsLock.Lock()
	defer activeRelayLogsLock.Unlock()
	if entry := activeRelayLogs[id]; entry != nil {
		entry.log.Attempts = attempts
		entry.log.TotalAttempts = len(attempts)
		if len(attempts) > 0 {
			last := attempts[len(attempts)-1]
			entry.log.ChannelId = last.ChannelID
			entry.log.ChannelName = last.ChannelName
			entry.log.ActualModelName = last.ModelName
		}
	}
}

func RelayLogFirstToken(id int64, timeMS int) {
	activeRelayLogsLock.Lock()
	defer activeRelayLogsLock.Unlock()
	if entry := activeRelayLogs[id]; entry != nil {
		entry.log.Ftut = timeMS
	}
}

func RelayLogActive() []model.RelayLog {
	activeRelayLogsLock.Lock()
	defer activeRelayLogsLock.Unlock()
	result := make([]model.RelayLog, 0, len(activeRelayLogs))
	now := time.Now()
	for _, entry := range activeRelayLogs {
		log := entry.log
		log.UseTime = int(now.Sub(entry.startedAt).Milliseconds())
		log.LiveChars = int(entry.chars.Load())
		result = append(result, log)
	}
	return result
}

func RelayLogCancel(id int64) bool {
	activeRelayLogsLock.Lock()
	defer activeRelayLogsLock.Unlock()
	entry := activeRelayLogs[id]
	if entry == nil {
		return false
	}
	entry.cancel(ErrRelayCanceledByAdmin)
	return true
}

func relayLogEnd(id int64) {
	activeRelayLogsLock.Lock()
	delete(activeRelayLogs, id)
	activeRelayLogsLock.Unlock()
}
