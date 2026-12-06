package op

import (
	"math"
	"sync"
	"testing"
	"time"

	dbpkg "github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
)

func TestChannelKeyRecordResultConcurrentAndPartialSave(t *testing.T) {
	ctx := setupSiteOpTestDB(t)

	ch := model.Channel{
		Name:    "ck-race-test",
		Type:    1,
		Enabled: true,
		Keys: []model.ChannelKey{
			{Enabled: true, ChannelKey: "sk-initial", Remark: "orig"},
			{Enabled: true, ChannelKey: "sk-to-delete", Remark: "del"},
		},
	}
	if err := dbpkg.GetDB().WithContext(ctx).Create(&ch).Error; err != nil {
		t.Fatalf("create channel failed: %v", err)
	}
	if err := channelRefreshCache(ctx); err != nil {
		t.Fatalf("channelRefreshCache failed: %v", err)
	}
	key1 := ch.Keys[0]
	key2 := ch.Keys[1]

	// 200 concurrent increments must not lose cost updates.
	const workers = 200
	const unitCost = 0.005
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		ts := int64(1000 + i)
		code := 200
		if i == workers-1 {
			code = 201
		}
		go func(lastUsed int64, status int) {
			defer wg.Done()
			<-start
			if err := ChannelKeyRecordResult(ch.ID, key1.ID, status, lastUsed, unitCost); err != nil {
				t.Errorf("ChannelKeyRecordResult failed: %v", err)
			}
		}(ts, code)
	}
	close(start)
	wg.Wait()

	// Out-of-order older timestamp must not overwrite newer status/timestamp.
	if err := ChannelKeyRecordResult(ch.ID, key1.ID, 500, 500, 0); err != nil {
		t.Fatalf("out-of-order record failed: %v", err)
	}

	// Simulate an admin editing key1's remark/enabled/channel_key directly in DB, and deleting key2,
	// before runtime ChannelKeySaveDB runs.
	if err := dbpkg.GetDB().WithContext(ctx).Model(&model.ChannelKey{}).Where("id = ?", key1.ID).
		Updates(map[string]any{"enabled": false, "channel_key": "sk-admin-rotated", "remark": "admin-edited"}).Error; err != nil {
		t.Fatalf("admin update failed: %v", err)
	}
	if err := ChannelKeyRecordResult(ch.ID, key2.ID, 200, 2000, 0.25); err != nil {
		t.Fatalf("record key2 failed: %v", err)
	}
	if err := dbpkg.GetDB().WithContext(ctx).Delete(&model.ChannelKey{}, key2.ID).Error; err != nil {
		t.Fatalf("delete key2 failed: %v", err)
	}

	if err := ChannelKeySaveDB(ctx); err != nil {
		t.Fatalf("ChannelKeySaveDB failed: %v", err)
	}

	var persistedKey1 model.ChannelKey
	if err := dbpkg.GetDB().WithContext(ctx).First(&persistedKey1, key1.ID).Error; err != nil {
		t.Fatalf("load persisted key1 failed: %v", err)
	}
	wantCost := float64(workers) * unitCost
	if math.Abs(persistedKey1.TotalCost-wantCost) > 1e-6 {
		t.Fatalf("TotalCost = %f, want %f", persistedKey1.TotalCost, wantCost)
	}
	if persistedKey1.LastUseTimeStamp != int64(1000+workers-1) || persistedKey1.StatusCode != 201 {
		t.Fatalf("unexpected latest status/timestamp: status=%d ts=%d", persistedKey1.StatusCode, persistedKey1.LastUseTimeStamp)
	}
	// Admin-edited fields must remain untouched.
	if persistedKey1.Enabled != false || persistedKey1.ChannelKey != "sk-admin-rotated" || persistedKey1.Remark != "admin-edited" {
		t.Fatalf("ChannelKeySaveDB overwrote admin fields: %+v", persistedKey1)
	}

	// Deleted key2 must not be resurrected by ChannelKeySaveDB.
	var deletedCount int64
	if err := dbpkg.GetDB().WithContext(ctx).Model(&model.ChannelKey{}).Where("id = ?", key2.ID).Count(&deletedCount).Error; err != nil {
		t.Fatalf("count deleted key2 failed: %v", err)
	}
	if deletedCount != 0 {
		t.Fatalf("ChannelKeySaveDB resurrected deleted key %d", key2.ID)
	}
}

func TestChannelUpdatePreservesUnflushedRuntimeMetricsAndPurgesDeletedKeys(t *testing.T) {
	ctx := setupSiteOpTestDB(t)

	ch := model.Channel{
		Name:    "ck-admin-update-test",
		Type:    1,
		Enabled: true,
		Keys: []model.ChannelKey{
			{Enabled: true, ChannelKey: "sk-keep", Remark: "before"},
			{Enabled: true, ChannelKey: "sk-remove", Remark: "remove-me"},
		},
	}
	if err := ChannelCreate(&ch, ctx); err != nil {
		t.Fatalf("ChannelCreate failed: %v", err)
	}
	key1 := ch.Keys[0]
	key2 := ch.Keys[1]

	// Accumulate unflushed runtime usage on both keys prior to admin ChannelUpdate.
	const preWorkers = 40
	const unitCost = 0.01
	for i := 0; i < preWorkers; i++ {
		if err := ChannelKeyRecordResult(ch.ID, key1.ID, 200, int64(2000+i), unitCost); err != nil {
			t.Fatalf("pre ChannelKeyRecordResult(key1) failed: %v", err)
		}
	}
	if err := ChannelKeyRecordResult(ch.ID, key2.ID, 200, 2500, 0.50); err != nil {
		t.Fatalf("pre ChannelKeyRecordResult(key2) failed: %v", err)
	}

	// Run real ChannelUpdate concurrently with more ChannelKeyRecordResult increments.
	const concWorkers = 60
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < concWorkers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			if err := ChannelKeyRecordResult(ch.ID, key1.ID, 200, int64(3000+idx), unitCost); err != nil {
				t.Errorf("concurrent ChannelKeyRecordResult(key1) failed: %v", err)
			}
		}(i)
	}

	newRemark := "after-admin-edit"
	newEnabled := false
	updateReq := &model.ChannelUpdateRequest{
		ID: ch.ID,
		KeysToUpdate: []model.ChannelKeyUpdateRequest{
			{ID: key1.ID, Enabled: &newEnabled, Remark: &newRemark},
		},
		KeysToDelete: []int{key2.ID},
		KeysToAdd: []model.ChannelKeyAddRequest{
			{Enabled: true, ChannelKey: "sk-added", Remark: "added"},
		},
	}

	var updated *model.Channel
	var updateErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		updated, updateErr = ChannelUpdate(updateReq, ctx)
	}()

	close(start)
	wg.Wait()

	if updateErr != nil {
		t.Fatalf("ChannelUpdate failed: %v", updateErr)
	}
	if updated == nil || len(updated.Keys) != 2 {
		t.Fatalf("expected 2 keys after update (1 kept + 1 added), got %+v", updated)
	}

	// key2 must be purged from both channelCache and channelKeyCache and rejected on further writes.
	if _, ok := channelKeyCache.Get(key2.ID); ok {
		t.Fatalf("deleted key2 (%d) still present in channelKeyCache", key2.ID)
	}
	if err := ChannelKeyRecordResult(ch.ID, key2.ID, 200, 9999, 1.0); err == nil {
		t.Fatalf("expected ChannelKeyRecordResult on deleted key2 to return error")
	}
	if _, ok := channelKeyCache.Get(key2.ID); ok {
		t.Fatalf("deleted key2 (%d) resurrected in channelKeyCache", key2.ID)
	}

	// Persist and verify DB has both admin edits and all unflushed + concurrent cost accruals.
	if err := ChannelKeySaveDB(ctx); err != nil {
		t.Fatalf("ChannelKeySaveDB failed: %v", err)
	}

	wantCost := float64(preWorkers+concWorkers) * unitCost
	cachedCh, err := ChannelGet(ch.ID, ctx)
	if err != nil {
		t.Fatalf("ChannelGet failed: %v", err)
	}
	var cachedKey1 *model.ChannelKey
	for i := range cachedCh.Keys {
		if cachedCh.Keys[i].ID == key1.ID {
			cachedKey1 = &cachedCh.Keys[i]
			break
		}
	}
	if cachedKey1 == nil {
		t.Fatalf("key1 missing from cached channel")
	}
	if cachedKey1.Remark != newRemark || cachedKey1.Enabled != newEnabled {
		t.Fatalf("cached key1 missing admin edits: %+v", *cachedKey1)
	}
	if math.Abs(cachedKey1.TotalCost-wantCost) > 1e-6 {
		t.Fatalf("cached key1 TotalCost = %f, want %f (ChannelUpdate clobbered unflushed cost)", cachedKey1.TotalCost, wantCost)
	}

	var dbKey1 model.ChannelKey
	if err := dbpkg.GetDB().WithContext(ctx).First(&dbKey1, key1.ID).Error; err != nil {
		t.Fatalf("load db key1 failed: %v", err)
	}
	if dbKey1.Remark != newRemark || dbKey1.Enabled != newEnabled {
		t.Fatalf("db key1 admin fields lost: %+v", dbKey1)
	}
	if math.Abs(dbKey1.TotalCost-wantCost) > 1e-6 {
		t.Fatalf("db key1 TotalCost = %f, want %f", dbKey1.TotalCost, wantCost)
	}
}

func TestChannelDelPreventsKeyResurrectionUnderConcurrency(t *testing.T) {
	ctx := setupSiteOpTestDB(t)

	ch := model.Channel{
		Name:    "ck-del-race-test",
		Type:    1,
		Enabled: true,
		Keys: []model.ChannelKey{
			{Enabled: true, ChannelKey: "sk-del-race", Remark: "race"},
		},
	}
	if err := ChannelCreate(&ch, ctx); err != nil {
		t.Fatalf("ChannelCreate failed: %v", err)
	}
	key := ch.Keys[0]

	start := make(chan struct{})
	stopWriters := make(chan struct{})
	var writerWG sync.WaitGroup
	for i := 0; i < 8; i++ {
		writerWG.Add(1)
		go func(worker int) {
			defer writerWG.Done()
			<-start
			for iter := 0; ; iter++ {
				select {
				case <-stopWriters:
					return
				default:
				}
				_ = ChannelKeyRecordResult(ch.ID, key.ID, 200, int64(5000+worker*1000+iter), 0.01)
			}
		}(i)
	}

	var delErr error
	delDone := make(chan struct{})
	go func() {
		defer close(delDone)
		<-start
		delErr = ChannelDel(ch.ID, ctx)
	}()

	close(start)
	<-delDone
	close(stopWriters)
	writerWG.Wait()

	if delErr != nil {
		t.Fatalf("ChannelDel failed: %v", delErr)
	}

	// Neither channel nor key may remain or resurrect in cache.
	if _, ok := channelCache.Get(ch.ID); ok {
		t.Fatalf("deleted channel %d still in channelCache", ch.ID)
	}
	if _, ok := channelKeyCache.Get(key.ID); ok {
		t.Fatalf("deleted key %d resurrected in channelKeyCache", key.ID)
	}
	if err := ChannelKeyRecordResult(ch.ID, key.ID, 200, 999999, 1.0); err == nil {
		t.Fatalf("expected ChannelKeyRecordResult after ChannelDel to return error")
	}
	if _, ok := channelKeyCache.Get(key.ID); ok {
		t.Fatalf("deleted key %d resurrected after post-delete call", key.ID)
	}

	if err := ChannelKeySaveDB(ctx); err != nil {
		t.Fatalf("ChannelKeySaveDB failed: %v", err)
	}
	var count int64
	if err := dbpkg.GetDB().WithContext(ctx).Model(&model.ChannelKey{}).Where("id = ?", key.ID).Count(&count).Error; err != nil {
		t.Fatalf("count key failed: %v", err)
	}
	if count != 0 {
		t.Fatalf("deleted key %d resurrected in DB", key.ID)
	}
}

func TestChannelDelSerializesWithStaleRefreshAndGetByName(t *testing.T) {
	t.Run("refreshByID_vs_delete", func(t *testing.T) {
		ctx := setupSiteOpTestDB(t)
		ch := model.Channel{
			Name:    "ck-stale-refresh-del",
			Type:    1,
			Enabled: true,
			Keys:    []model.ChannelKey{{Enabled: true, ChannelKey: "sk-stale-1", Remark: "r1"}},
		}
		if err := ChannelCreate(&ch, ctx); err != nil {
			t.Fatalf("ChannelCreate failed: %v", err)
		}
		keyID := ch.Keys[0].ID

		dbReadDone := make(chan struct{})
		releaseRefresh := make(chan struct{})
		testChannelAfterDBReadHook = func() {
			close(dbReadDone)
			<-releaseRefresh
		}
		t.Cleanup(func() { testChannelAfterDBReadHook = nil })

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = channelRefreshCacheByID(ch.ID, ctx)
		}()

		// Wait until refresh has finished reading DB and is paused before cache write.
		<-dbReadDone

		delDone := make(chan error, 1)
		go func() {
			delDone <- ChannelDel(ch.ID, ctx)
		}()

		// ChannelDel must be blocked behind channelLifecycleMu until refresh finishes;
		// once refresh completes, ChannelDel must run after it and leave cache empty.
		select {
		case err := <-delDone:
			t.Fatalf("ChannelDel finished while refresh held RLock (err=%v); stale refresh could resurrect cache", err)
		case <-time.After(40 * time.Millisecond):
		}

		close(releaseRefresh)
		wg.Wait()
		if err := <-delDone; err != nil {
			t.Fatalf("ChannelDel failed: %v", err)
		}

		if _, ok := channelCache.Get(ch.ID); ok {
			t.Fatalf("stale channelRefreshCacheByID resurrected deleted channel %d", ch.ID)
		}
		if _, ok := channelKeyCache.Get(keyID); ok {
			t.Fatalf("stale channelRefreshCacheByID resurrected deleted key %d", keyID)
		}
	})

	t.Run("getByName_vs_delete", func(t *testing.T) {
		ctx := setupSiteOpTestDB(t)
		ch := model.Channel{
			Name:    "ck-stale-getbyname-del",
			Type:    1,
			Enabled: true,
			Keys:    []model.ChannelKey{{Enabled: true, ChannelKey: "sk-stale-2", Remark: "r2"}},
		}
		if err := ChannelCreate(&ch, ctx); err != nil {
			t.Fatalf("ChannelCreate failed: %v", err)
		}
		keyID := ch.Keys[0].ID

		dbReadDone := make(chan struct{})
		releaseLookup := make(chan struct{})
		testChannelAfterDBReadHook = func() {
			close(dbReadDone)
			<-releaseLookup
		}
		t.Cleanup(func() { testChannelAfterDBReadHook = nil })

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = ChannelGetByName(ch.Name, ctx)
		}()

		<-dbReadDone

		delDone := make(chan error, 1)
		go func() {
			delDone <- ChannelDel(ch.ID, ctx)
		}()

		select {
		case err := <-delDone:
			t.Fatalf("ChannelDel finished while ChannelGetByName held RLock (err=%v)", err)
		case <-time.After(40 * time.Millisecond):
		}

		close(releaseLookup)
		wg.Wait()
		if err := <-delDone; err != nil {
			t.Fatalf("ChannelDel failed: %v", err)
		}

		if _, ok := channelCache.Get(ch.ID); ok {
			t.Fatalf("stale ChannelGetByName resurrected deleted channel %d", ch.ID)
		}
		if _, ok := channelKeyCache.Get(keyID); ok {
			t.Fatalf("stale ChannelGetByName resurrected deleted key %d", keyID)
		}
	})
}

func TestChannelRefreshSameSecondPreservesRuntimeStatusCode(t *testing.T) {
	ctx := setupSiteOpTestDB(t)

	const sameSec int64 = 1765000000
	ch := model.Channel{
		Name:    "ck-same-second-status",
		Type:    1,
		Enabled: true,
		Keys: []model.ChannelKey{
			{
				Enabled:          true,
				ChannelKey:       "sk-same-sec",
				Remark:           "before",
				StatusCode:       200,
				LastUseTimeStamp: sameSec,
			},
		},
	}
	if err := ChannelCreate(&ch, ctx); err != nil {
		t.Fatalf("ChannelCreate failed: %v", err)
	}
	keyID := ch.Keys[0].ID

	// Runtime update within the same second records a newer status code (429) in cache only.
	if err := ChannelKeyRecordResult(ch.ID, keyID, 429, sameSec, 0.05); err != nil {
		t.Fatalf("ChannelKeyRecordResult failed: %v", err)
	}

	// Admin updates remark before flush, refreshing from DB where StatusCode is still 200 at sameSec.
	newRemark := "after"
	updated, err := ChannelUpdate(&model.ChannelUpdateRequest{
		ID: ch.ID,
		KeysToUpdate: []model.ChannelKeyUpdateRequest{
			{ID: keyID, Remark: &newRemark},
		},
	}, ctx)
	if err != nil {
		t.Fatalf("ChannelUpdate failed: %v", err)
	}
	if len(updated.Keys) != 1 || updated.Keys[0].StatusCode != 429 {
		t.Fatalf("expected same-second runtime status 429 preserved across refresh, got %+v", updated.Keys)
	}

	if err := ChannelKeySaveDB(ctx); err != nil {
		t.Fatalf("ChannelKeySaveDB failed: %v", err)
	}
	var dbKey model.ChannelKey
	if err := dbpkg.GetDB().WithContext(ctx).First(&dbKey, keyID).Error; err != nil {
		t.Fatalf("load dbKey failed: %v", err)
	}
	if dbKey.StatusCode != 429 || dbKey.Remark != newRemark {
		t.Fatalf("dbKey = %+v, want StatusCode=429 Remark=%q", dbKey, newRemark)
	}
}
