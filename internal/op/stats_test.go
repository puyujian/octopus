package op

import (
	"sync"
	"testing"

	"github.com/bestruirui/octopus/internal/model"
)

func TestStatsConcurrentUpdatesAccumulate(t *testing.T) {
	const id = 900001
	const count = 256
	t.Cleanup(func() {
		statsChannelCache.Del(id)
		delete(statsChannelCacheNeedUpdate, id)
		statsModelCache.Del(id)
		delete(statsModelCacheNeedUpdate, id)
		statsAPIKeyCache.Del(id)
		delete(statsAPIKeyCacheNeedUpdate, id)
	})

	metrics := model.StatsMetrics{InputToken: 4, OutputToken: 2, RequestSuccess: 1}
	start := make(chan struct{})
	var group sync.WaitGroup
	for range count {
		group.Go(func() {
			<-start
			StatsChannelUpdate(id, metrics)
			StatsModelUpdate(model.StatsModel{ID: id, StatsMetrics: metrics})
			StatsAPIKeyUpdate(id, metrics)
		})
	}
	close(start)
	group.Wait()

	modelStats, _ := statsModelCache.Get(id)
	for name, got := range map[string]model.StatsMetrics{
		"channel": StatsChannelGet(id).StatsMetrics,
		"model":   modelStats.StatsMetrics,
		"api key": StatsAPIKeyGet(id).StatsMetrics,
	} {
		if got.InputToken != count*4 || got.OutputToken != count*2 || got.RequestSuccess != count {
			t.Errorf("%s lost concurrent updates: %+v", name, got)
		}
	}
}
