package task

import (
	"context"
	"time"

	"github.com/bestruirui/octopus/internal/helper"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/utils/log"
)

func ChannelBaseUrlDelayTask() {
	ChannelBaseUrlDelayTaskWithContext(context.Background())
}

func ChannelBaseUrlDelayTaskWithContext(parent context.Context) {
	if parent == nil {
		parent = context.Background()
	}
	log.Debugf("channel base url delay task started")
	startTime := time.Now()
	defer func() {
		log.Debugf("channel base url delay task finished, update time: %s", time.Since(startTime))
	}()
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	channels, err := op.ChannelList(ctx)
	if err != nil {
		log.Errorf("failed to list channels: %v", err)
		return
	}
	for _, channel := range channels {
		if ctx.Err() != nil {
			return
		}
		helper.ChannelBaseUrlDelayUpdate(&channel, ctx)
	}
}
