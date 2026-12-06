package op

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	model2 "github.com/bestruirui/octopus/internal/transformer/outbound"
	"github.com/bestruirui/octopus/internal/utils/cache"
	"github.com/bestruirui/octopus/internal/utils/log"
	"github.com/bestruirui/octopus/internal/utils/xstrings"
	"gorm.io/gorm"
)

var channelCache = cache.New[int, model.Channel](16)
var channelKeyCache = cache.New[int, model.ChannelKey](16)
var channelKeyCacheNeedUpdate = make(map[int]struct{})
var channelKeyCacheNeedUpdateLock sync.Mutex
var channelKeyRuntimeLock sync.Mutex
// channelLifecycleMu serializes channel deletion (write lock) against DB-backed
// cache refreshes/lookups (read lock) so a stale DB read can never resurrect a
// concurrently deleted channel/key in memory.
// Lock order: channelLifecycleMu -> channelKeyRuntimeLock -> channelKeyCacheNeedUpdateLock.
var channelLifecycleMu sync.RWMutex
var channelModelRoutesLock sync.Mutex

// testChannelAfterDBReadHook is an optional in-package test hook invoked after
// DB reads complete and before cache mutation under channelLifecycleMu.RLock.
var testChannelAfterDBReadHook func()

func ChannelList(ctx context.Context) ([]model.Channel, error) {
	channels := make([]model.Channel, 0, channelCache.Len())
	for _, channel := range channelCache.GetAll() {
		channel, visible := visibleSiteChannel(channel)
		if !visible {
			continue
		}
		normalizeChannelProxyFields(&channel)
		channels = append(channels, channel)
	}
	return channels, nil
}

func normalizeChannelProxyFields(channel *model.Channel) {
	if channel == nil {
		return
	}
	if channel.ProxyMode == "" {
		channel.ProxyMode = model.ProxyUsageModeDirect
	}
	if channel.ProxyMode != model.ProxyUsageModePool {
		channel.ProxyConfigID = nil
	}
	channel.Proxy = channel.ProxyMode != model.ProxyUsageModeDirect
	channel.ChannelProxy = nil
	channel.ModelRoutes = channel.ModelRoutes.Normalize()
}

func ChannelCreate(channel *model.Channel, ctx context.Context) error {
	if channel == nil {
		return fmt.Errorf("channel is nil")
	}
	if !channel.Type.Valid() {
		return fmt.Errorf("invalid channel type: %d", channel.Type)
	}
	channel.ModelRoutes.Learned = nil
	channel.ModelRoutes = channel.ModelRoutes.Normalize()
	if channel.ProxyMode == "" {
		channel.ProxyMode = model.ProxyUsageModeDirect
	}
	if err := channel.ProxyMode.Validate(false); err != nil {
		return err
	}
	if channel.ProxyMode == model.ProxyUsageModePool {
		if channel.ProxyConfigID == nil || *channel.ProxyConfigID <= 0 {
			return fmt.Errorf("proxy config id is required when proxy mode is pool")
		}
		if _, err := ProxyURLForConfig(*channel.ProxyConfigID, ctx); err != nil {
			return err
		}
	} else {
		channel.ProxyConfigID = nil
	}
	if err := db.GetDB().WithContext(ctx).Create(channel).Error; err != nil {
		return err
	}
	normalizeChannelProxyFields(channel)
	channelKeyRuntimeLock.Lock()
	replaceChannelCacheLocked(*channel, false)
	channelKeyRuntimeLock.Unlock()
	return nil
}

// mergeCachedChannelKeyRuntimeLocked merges in-memory runtime fields (TotalCost,
// StatusCode, LastUseTimeStamp) into DB-loaded keys so admin refreshes never clobber
// unflushed runtime accruals. Caller must hold channelKeyRuntimeLock.
func mergeCachedChannelKeyRuntimeLocked(ch *model.Channel, oldCh *model.Channel) {
	if ch == nil || len(ch.Keys) == 0 {
		return
	}
	var oldByID map[int]model.ChannelKey
	if oldCh != nil && len(oldCh.Keys) > 0 {
		oldByID = make(map[int]model.ChannelKey, len(oldCh.Keys))
		for _, okKey := range oldCh.Keys {
			if okKey.ID != 0 {
				oldByID[okKey.ID] = okKey
			}
		}
	}
	for i := range ch.Keys {
		k := &ch.Keys[i]
		if k.ID == 0 {
			continue
		}
		cached, ok := channelKeyCache.Get(k.ID)
		if !ok && oldByID != nil {
			cached, ok = oldByID[k.ID]
		}
		if !ok {
			continue
		}
		if cached.TotalCost > k.TotalCost {
			k.TotalCost = cached.TotalCost
		}
		if cached.LastUseTimeStamp > k.LastUseTimeStamp ||
			(cached.LastUseTimeStamp == k.LastUseTimeStamp && cached.StatusCode != 0) {
			k.LastUseTimeStamp = cached.LastUseTimeStamp
			k.StatusCode = cached.StatusCode
		}
	}
}

// replaceChannelCacheLocked replaces a channel and its keys in memory while preserving
// unflushed runtime metrics on surviving keys and purging deleted keys from cache and
// dirty tracking. Caller must hold channelKeyRuntimeLock.
func replaceChannelCacheLocked(ch model.Channel, mergeRuntime bool) model.Channel {
	normalizeChannelProxyFields(&ch)
	ch.Stats = nil

	oldCh, hasOld := channelCache.Get(ch.ID)
	if mergeRuntime {
		var oldPtr *model.Channel
		if hasOld {
			oldPtr = &oldCh
		}
		mergeCachedChannelKeyRuntimeLocked(&ch, oldPtr)
	}

	// Copy Keys slice so callers reading snapshots cannot mutate cached storage.
	if len(ch.Keys) > 0 {
		keysCopy := make([]model.ChannelKey, len(ch.Keys))
		copy(keysCopy, ch.Keys)
		ch.Keys = keysCopy
	}

	surviving := make(map[int]struct{}, len(ch.Keys))
	for _, k := range ch.Keys {
		if k.ID != 0 {
			surviving[k.ID] = struct{}{}
			channelKeyCache.Set(k.ID, k)
		}
	}

	if hasOld && len(oldCh.Keys) > 0 {
		var removed []int
		for _, oldK := range oldCh.Keys {
			if oldK.ID == 0 {
				continue
			}
			if _, ok := surviving[oldK.ID]; !ok {
				channelKeyCache.Del(oldK.ID)
				removed = append(removed, oldK.ID)
			}
		}
		if len(removed) > 0 {
			channelKeyCacheNeedUpdateLock.Lock()
			for _, id := range removed {
				delete(channelKeyCacheNeedUpdate, id)
			}
			channelKeyCacheNeedUpdateLock.Unlock()
		}
	}

	channelCache.Set(ch.ID, ch)
	return ch
}

// deleteChannelCacheLocked removes a channel and all its known keys from memory cache
// and pending dirty-update tracking. Caller must hold channelKeyRuntimeLock.
func deleteChannelCacheLocked(id int, extraKeys []model.ChannelKey) {
	keyIDs := make(map[int]struct{}, len(extraKeys))
	for _, k := range extraKeys {
		if k.ID != 0 {
			keyIDs[k.ID] = struct{}{}
		}
	}
	if cached, ok := channelCache.Get(id); ok {
		for _, k := range cached.Keys {
			if k.ID != 0 {
				keyIDs[k.ID] = struct{}{}
			}
		}
	}
	channelCache.Del(id)
	if len(keyIDs) > 0 {
		channelKeyCacheNeedUpdateLock.Lock()
		for kID := range keyIDs {
			channelKeyCache.Del(kID)
			delete(channelKeyCacheNeedUpdate, kID)
		}
		channelKeyCacheNeedUpdateLock.Unlock()
	}
}

// ChannelKeyRecordResult atomically accumulates runtime usage (deltaCost, statusCode,
// lastUsedAt) for a channel key without overwriting admin-edited fields, losing
// concurrent cost increments, or resurrecting deleted channels/keys in cache.
func ChannelKeyRecordResult(channelID, keyID int, statusCode int, lastUsedAt int64, deltaCost float64) error {
	if keyID == 0 || channelID == 0 {
		return fmt.Errorf("invalid channel key")
	}

	channelKeyRuntimeLock.Lock()
	defer channelKeyRuntimeLock.Unlock()

	ch, chFound := channelCache.Get(channelID)
	if !chFound {
		return fmt.Errorf("channel not found")
	}
	keyIdx := -1
	for i := range ch.Keys {
		if ch.Keys[i].ID == keyID {
			keyIdx = i
			break
		}
	}
	if keyIdx < 0 {
		return fmt.Errorf("channel key not found")
	}

	// Start from the latest admin-owned fields on ch.Keys[keyIdx], merging any newer
	// runtime fields from channelKeyCache.
	key := ch.Keys[keyIdx]
	if cached, ok := channelKeyCache.Get(keyID); ok {
		if cached.TotalCost > key.TotalCost {
			key.TotalCost = cached.TotalCost
		}
		if cached.LastUseTimeStamp > key.LastUseTimeStamp ||
			(cached.LastUseTimeStamp == key.LastUseTimeStamp && cached.StatusCode != 0) {
			key.LastUseTimeStamp = cached.LastUseTimeStamp
			key.StatusCode = cached.StatusCode
		}
	}

	if deltaCost != 0 {
		key.TotalCost += deltaCost
	}
	if lastUsedAt >= key.LastUseTimeStamp {
		key.LastUseTimeStamp = lastUsedAt
		key.StatusCode = statusCode
	}

	keys := make([]model.ChannelKey, len(ch.Keys))
	copy(keys, ch.Keys)
	keys[keyIdx] = key
	ch.Keys = keys
	channelCache.Set(channelID, ch)
	channelKeyCache.Set(keyID, key)

	channelKeyCacheNeedUpdateLock.Lock()
	channelKeyCacheNeedUpdate[keyID] = struct{}{}
	channelKeyCacheNeedUpdateLock.Unlock()
	return nil
}

// ChannelKeyUpdate 仅更新 ChannelKey 的内存缓存（不落库），并标记为需要在 SaveCache 时写入数据库。
func ChannelKeyUpdate(key model.ChannelKey) error {
	if key.ID == 0 || key.ChannelID == 0 {
		return fmt.Errorf("invalid channel key")
	}
	channelKeyRuntimeLock.Lock()
	defer channelKeyRuntimeLock.Unlock()

	ch, ok := channelCache.Get(key.ChannelID)
	if !ok {
		return fmt.Errorf("channel not found")
	}
	keyIdx := -1
	for i := range ch.Keys {
		if ch.Keys[i].ID == key.ID {
			keyIdx = i
			break
		}
	}
	if keyIdx < 0 {
		return fmt.Errorf("channel key not found")
	}
	keys := make([]model.ChannelKey, len(ch.Keys))
	copy(keys, ch.Keys)
	keys[keyIdx] = key
	ch.Keys = keys
	channelCache.Set(key.ChannelID, ch)
	channelKeyCache.Set(key.ID, key)
	channelKeyCacheNeedUpdateLock.Lock()
	channelKeyCacheNeedUpdate[key.ID] = struct{}{}
	channelKeyCacheNeedUpdateLock.Unlock()
	return nil
}
func ChannelBaseUrlUpdate(channelID int, baseUrl []model.BaseUrl) error {
	channelKeyRuntimeLock.Lock()
	defer channelKeyRuntimeLock.Unlock()

	ch, ok := channelCache.Get(channelID)
	if !ok {
		return fmt.Errorf("channel not found")
	}
	// Copy to decouple callers from internal cache storage.
	if baseUrl == nil {
		ch.BaseUrls = nil
	} else {
		cp := make([]model.BaseUrl, len(baseUrl))
		copy(cp, baseUrl)
		ch.BaseUrls = cp
	}
	channelCache.Set(channelID, ch)
	return nil
}

// ChannelKeySaveDB 将运行时更新过的 ChannelKey 运行时统计字段写入数据库。
// 仅按 ID UPDATE 运行时三列（total_cost / status_code / last_use_time_stamp），
// 不覆写管理员并发修改的 enabled / channel_key / remark，也不会复活已删除的 key。
func ChannelKeySaveDB(ctx context.Context) error {
	channelKeyRuntimeLock.Lock()
	channelKeyCacheNeedUpdateLock.Lock()
	keyIDs := make([]int, 0, len(channelKeyCacheNeedUpdate))
	for id := range channelKeyCacheNeedUpdate {
		keyIDs = append(keyIDs, id)
	}
	channelKeyCacheNeedUpdate = make(map[int]struct{})
	channelKeyCacheNeedUpdateLock.Unlock()

	rows := make([]model.ChannelKey, 0, len(keyIDs))
	for _, id := range keyIDs {
		k, ok := channelKeyCache.Get(id)
		if ok {
			rows = append(rows, k)
		}
	}
	channelKeyRuntimeLock.Unlock()

	if len(rows) == 0 {
		return nil
	}

	err := db.GetDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, row := range rows {
			if err := tx.Model(&model.ChannelKey{}).
				Where("id = ?", row.ID).
				Updates(map[string]any{
					"total_cost":          row.TotalCost,
					"status_code":         row.StatusCode,
					"last_use_time_stamp": row.LastUseTimeStamp,
				}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		channelKeyRuntimeLock.Lock()
		channelKeyCacheNeedUpdateLock.Lock()
		for _, id := range keyIDs {
			if _, stillCached := channelKeyCache.Get(id); stillCached {
				channelKeyCacheNeedUpdate[id] = struct{}{}
			}
		}
		channelKeyCacheNeedUpdateLock.Unlock()
		channelKeyRuntimeLock.Unlock()
		return err
	}
	return nil
}

func ChannelUpdate(req *model.ChannelUpdateRequest, ctx context.Context) (*model.Channel, error) {
	existingChannel, ok := channelCache.Get(req.ID)
	if !ok {
		return nil, fmt.Errorf("channel not found")
	}
	normalizeChannelProxyFields(&existingChannel)
	if !req.BypassManagedCheck {
		if _, managed, err := ChannelManagedBinding(req.ID, ctx); err != nil {
			return nil, err
		} else if managed {
			return nil, fmt.Errorf("managed site channel is read-only; please edit it from the site account")
		}
	}

	tx := db.GetDB().WithContext(ctx).Begin()
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	var selectFields []string
	updates := model.Channel{ID: req.ID}
	if req.Type != nil && !req.Type.Valid() {
		tx.Rollback()
		return nil, fmt.Errorf("invalid channel type: %d", *req.Type)
	}

	if req.Name != nil {
		selectFields = append(selectFields, "name")
		updates.Name = *req.Name
	}
	if req.Type != nil {
		selectFields = append(selectFields, "type")
		updates.Type = *req.Type
	}

	routesTouched := req.ModelRoutes != nil || len(req.ResetLearnedModels) > 0 || req.BaseUrls != nil || req.Model != nil || req.CustomModel != nil
	if req.Type != nil && *req.Type == model2.OutboundTypeAuto && existingChannel.Type != model2.OutboundTypeAuto {
		routesTouched = true
	}
	if routesTouched {
		routes := existingChannel.ModelRoutes.Normalize()
		if req.Type != nil && *req.Type == model2.OutboundTypeAuto && existingChannel.Type.IsConcrete() && req.ModelRoutes == nil {
			routes.FallbackType = existingChannel.Type
		}
		if req.ModelRoutes != nil {
			incoming := req.ModelRoutes.Normalize()
			routes.FallbackType = incoming.FallbackType
			routes.Overrides = incoming.Overrides
		}
		if req.BaseUrls != nil {
			routes.Learned = nil
		}
		for _, modelName := range req.ResetLearnedModels {
			delete(routes.Learned, model.NormalizeChannelModelRouteKey(modelName))
		}
		effectiveModel := existingChannel.Model
		if req.Model != nil {
			effectiveModel = *req.Model
		}
		effectiveCustomModel := existingChannel.CustomModel
		if req.CustomModel != nil {
			effectiveCustomModel = *req.CustomModel
		}
		routes = pruneChannelModelRoutes(routes, xstrings.SplitTrimCompact(",", effectiveModel, effectiveCustomModel))
		selectFields = append(selectFields, "model_routes")
		updates.ModelRoutes = routes.Normalize()
	}
	if req.Enabled != nil {
		selectFields = append(selectFields, "enabled")
		updates.Enabled = *req.Enabled
	}
	if req.BaseUrls != nil {
		selectFields = append(selectFields, "base_urls")
		updates.BaseUrls = *req.BaseUrls
	}
	if req.Model != nil {
		selectFields = append(selectFields, "model")
		updates.Model = *req.Model
	}
	if req.CustomModel != nil {
		selectFields = append(selectFields, "custom_model")
		updates.CustomModel = *req.CustomModel
	}
	effectiveProxyMode := existingChannel.ProxyMode
	effectiveProxyConfigID := existingChannel.ProxyConfigID
	proxyTouched := false
	if req.ProxyMode != nil {
		proxyTouched = true
		effectiveProxyMode = *req.ProxyMode
		selectFields = append(selectFields, "proxy_mode")
		updates.ProxyMode = *req.ProxyMode
	}
	if req.ProxyConfigID != nil || req.ProxyMode != nil {
		proxyTouched = true
		if effectiveProxyMode == model.ProxyUsageModePool {
			if req.ProxyConfigID != nil {
				selectFields = append(selectFields, "proxy_config_id")
				effectiveProxyConfigID = req.ProxyConfigID
				updates.ProxyConfigID = req.ProxyConfigID
			}
		} else {
			selectFields = append(selectFields, "proxy_config_id")
			effectiveProxyConfigID = nil
			updates.ProxyConfigID = nil
		}
	}
	if proxyTouched {
		if effectiveProxyMode == "" {
			effectiveProxyMode = model.ProxyUsageModeDirect
		}
		if err := effectiveProxyMode.Validate(false); err != nil {
			tx.Rollback()
			return nil, err
		}
		if effectiveProxyMode == model.ProxyUsageModePool {
			if effectiveProxyConfigID == nil || *effectiveProxyConfigID <= 0 {
				tx.Rollback()
				return nil, fmt.Errorf("proxy config id is required when proxy mode is pool")
			}
			if _, err := ProxyURLForConfig(*effectiveProxyConfigID, ctx); err != nil {
				tx.Rollback()
				return nil, err
			}
		}
	}
	if req.AutoSync != nil {
		selectFields = append(selectFields, "auto_sync")
		updates.AutoSync = *req.AutoSync
	}
	if req.AutoGroup != nil {
		selectFields = append(selectFields, "auto_group")
		updates.AutoGroup = *req.AutoGroup
	}
	if req.CustomHeader != nil {
		selectFields = append(selectFields, "custom_header")
		updates.CustomHeader = *req.CustomHeader
	}
	if req.WSMode != nil {
		selectFields = append(selectFields, "ws_mode")
		updates.WSMode = req.WSMode.Normalize()
	}
	if req.ParamOverride != nil {
		selectFields = append(selectFields, "param_override")
		updates.ParamOverride = req.ParamOverride
	}
	if req.MatchRegex != nil {
		selectFields = append(selectFields, "match_regex")
		updates.MatchRegex = req.MatchRegex
	}

	// 只有当有字段需要更新时才执行 UPDATE
	if len(selectFields) > 0 {
		if err := tx.Model(&model.Channel{}).Where("id = ?", req.ID).Select(selectFields).Updates(&updates).Error; err != nil {
			tx.Rollback()
			return nil, fmt.Errorf("failed to update channel: %w", err)
		}
	}

	// 删除 keys
	if len(req.KeysToDelete) > 0 {
		if err := tx.Where("id IN ? AND channel_id = ?", req.KeysToDelete, req.ID).Delete(&model.ChannelKey{}).Error; err != nil {
			tx.Rollback()
			return nil, fmt.Errorf("failed to delete channel keys: %w", err)
		}
	}

	// 更新 keys（逐条，只更新提供的字段）
	if len(req.KeysToUpdate) > 0 {
		for _, ku := range req.KeysToUpdate {
			updates := map[string]interface{}{}
			if ku.Enabled != nil {
				updates["enabled"] = *ku.Enabled
			}
			if ku.ChannelKey != nil {
				updates["channel_key"] = *ku.ChannelKey
			}
			if ku.Remark != nil {
				updates["remark"] = *ku.Remark
			}
			if len(updates) == 0 {
				continue
			}
			if err := tx.Model(&model.ChannelKey{}).
				Where("id = ? AND channel_id = ?", ku.ID, req.ID).
				Updates(updates).Error; err != nil {
				tx.Rollback()
				return nil, fmt.Errorf("failed to update channel key %d: %w", ku.ID, err)
			}
		}
	}

	// 新增 keys
	if len(req.KeysToAdd) > 0 {
		newKeys := make([]model.ChannelKey, 0, len(req.KeysToAdd))
		for _, ka := range req.KeysToAdd {
			newKeys = append(newKeys, model.ChannelKey{
				ChannelID:  req.ID,
				Enabled:    ka.Enabled,
				ChannelKey: ka.ChannelKey,
				Remark:     ka.Remark,
			})
		}
		if err := tx.Create(&newKeys).Error; err != nil {
			tx.Rollback()
			return nil, fmt.Errorf("failed to create channel keys: %w", err)
		}
	}

	if err := tx.Commit().Error; err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	// 刷新缓存并返回最新数据（在 channelKeyRuntimeLock 下合并未落盘运行时统计）
	channel, err := channelRefreshCacheByIDSnapshot(req.ID, ctx)
	if err != nil {
		return nil, err
	}
	resetBalancerStateForChannel(req.ID)
	return channel, nil
}

func pruneChannelModelRoutes(routes model.ChannelModelRoutes, modelNames []string) model.ChannelModelRoutes {
	configured := make(map[string]struct{}, len(modelNames))
	for _, modelName := range modelNames {
		if key := model.NormalizeChannelModelRouteKey(modelName); key != "" {
			configured[key] = struct{}{}
		}
	}
	for key := range routes.Overrides {
		if _, ok := configured[key]; !ok {
			delete(routes.Overrides, key)
		}
	}
	for key := range routes.Learned {
		if _, ok := configured[key]; !ok {
			delete(routes.Learned, key)
		}
	}
	return routes.Normalize()
}

// ChannelModelRouteLearn atomically merges one runtime-learned route without
// overwriting manual overrides or concurrent learning for another model.
func ChannelModelRouteLearn(channelID int, modelName string, routeType model2.OutboundType, ctx context.Context) error {
	key := model.NormalizeChannelModelRouteKey(modelName)
	if channelID <= 0 || key == "" || !routeType.IsConcrete() {
		return fmt.Errorf("invalid learned channel model route")
	}
	channelModelRoutesLock.Lock()
	defer channelModelRoutesLock.Unlock()

	var channel model.Channel
	if err := db.GetDB().WithContext(ctx).First(&channel, channelID).Error; err != nil {
		return err
	}
	if channel.Type != model2.OutboundTypeAuto {
		return nil
	}
	routes := channel.ModelRoutes.Normalize()
	if _, overridden := routes.Overrides[key]; overridden {
		return nil
	}
	if routes.Learned == nil {
		routes.Learned = make(map[string]model2.OutboundType)
	}
	if existing, ok := routes.Learned[key]; ok && existing == routeType {
		return nil
	}
	routes.Learned[key] = routeType
	channel.ModelRoutes = routes.Normalize()
	if err := db.GetDB().WithContext(ctx).Model(&model.Channel{}).Where("id = ?", channelID).
		Select("model_routes").Updates(&channel).Error; err != nil {
		return err
	}
	return channelRefreshCacheByID(channelID, ctx)
}

func ChannelEnabled(id int, enabled bool, ctx context.Context) error {
	if _, ok := channelCache.Get(id); !ok {
		return fmt.Errorf("channel not found")
	}
	if _, managed, err := ChannelManagedBinding(id, ctx); err != nil {
		return err
	} else if managed {
		return fmt.Errorf("managed site channel is read-only; please enable or disable it from the site account")
	}
	if err := db.GetDB().WithContext(ctx).Model(&model.Channel{}).Where("id = ?", id).Update("enabled", enabled).Error; err != nil {
		return err
	}
	channelKeyRuntimeLock.Lock()
	if current, ok := channelCache.Get(id); ok {
		current.Enabled = enabled
		normalizeChannelProxyFields(&current)
		channelCache.Set(id, current)
	}
	channelKeyRuntimeLock.Unlock()
	resetBalancerStateForChannel(id)
	return nil
}

func ChannelEnabledManaged(id int, enabled bool, ctx context.Context) error {
	if _, ok := channelCache.Get(id); !ok {
		return fmt.Errorf("channel not found")
	}
	if err := db.GetDB().WithContext(ctx).Model(&model.Channel{}).Where("id = ?", id).Update("enabled", enabled).Error; err != nil {
		return err
	}
	channelKeyRuntimeLock.Lock()
	if current, ok := channelCache.Get(id); ok {
		current.Enabled = enabled
		normalizeChannelProxyFields(&current)
		channelCache.Set(id, current)
	}
	channelKeyRuntimeLock.Unlock()
	resetBalancerStateForChannel(id)
	return nil
}

func ChannelDel(id int, ctx context.Context) error {
	return channelDel(id, ctx, false)
}

func ChannelDelManaged(id int, ctx context.Context) error {
	if _, managed, err := ChannelManagedBinding(id, ctx); err != nil {
		return err
	} else if !managed {
		return fmt.Errorf("channel is not a managed site channel")
	}
	return channelDel(id, ctx, true)
}

func channelDel(id int, ctx context.Context, bypassManagedCheck bool) error {
	ch, ok := channelCache.Get(id)
	if !ok {
		return fmt.Errorf("channel not found")
	}
	if !bypassManagedCheck {
		if _, managed, err := ChannelManagedBinding(id, ctx); err != nil {
			return err
		} else if managed {
			return fmt.Errorf("managed site channel cannot be deleted directly; delete the site account or site binding instead")
		}
	}

	// Serialize deletion (DB commit + cache purge) against DB-backed refreshes so
	// no stale DB snapshot from ChannelGetByName / channelRefreshCacheByID can
	// re-populate cache after commit.
	var affectedGroupIDs []int
	deleteErr := func() error {
		channelLifecycleMu.Lock()
		defer channelLifecycleMu.Unlock()

		// 开启事务
		tx := db.GetDB().WithContext(ctx).Begin()
		defer func() {
			if r := recover(); r != nil {
				tx.Rollback()
				panic(r)
			}
		}()

		// 获取所有受影响的 GroupID，用于刷新缓存
		if err := tx.Model(&model.GroupItem{}).
			Where("channel_id = ?", id).
			Pluck("group_id", &affectedGroupIDs).Error; err != nil {
			tx.Rollback()
			return fmt.Errorf("failed to get affected groups: %w", err)
		}

		// 删除所有引用该渠道的 GroupItem
		if err := tx.Where("channel_id = ?", id).Delete(&model.GroupItem{}).Error; err != nil {
			tx.Rollback()
			return fmt.Errorf("failed to delete group items: %w", err)
		}

		// 删除渠道 keys
		if err := tx.Where("channel_id = ?", id).Delete(&model.ChannelKey{}).Error; err != nil {
			tx.Rollback()
			return fmt.Errorf("failed to delete channel keys: %w", err)
		}

		// 删除统计数据
		if err := tx.Where("channel_id = ?", id).Delete(&model.StatsChannel{}).Error; err != nil {
			tx.Rollback()
			return fmt.Errorf("failed to delete channel stats: %w", err)
		}

		if err := tx.Where("channel_id = ?", id).Delete(&model.ChannelModelHealth{}).Error; err != nil {
			tx.Rollback()
			return fmt.Errorf("failed to delete channel model health: %w", err)
		}

		// 删除渠道
		if err := tx.Delete(&model.Channel{}, id).Error; err != nil {
			tx.Rollback()
			return fmt.Errorf("failed to delete channel: %w", err)
		}

		if err := tx.Commit().Error; err != nil {
			return fmt.Errorf("failed to commit transaction: %w", err)
		}

		// 删除缓存（受 channelLifecycleMu + channelKeyRuntimeLock 保护，避免与并发刷新/记账交错复活）
		channelKeyRuntimeLock.Lock()
		deleteChannelCacheLocked(id, ch.Keys)
		channelKeyRuntimeLock.Unlock()
		return nil
	}()
	if deleteErr != nil {
		return deleteErr
	}
	StatsChannelDel(id)
	resetBalancerStateForChannel(id)

	// 刷新受影响的分组缓存
	for _, groupID := range affectedGroupIDs {
		if err := groupRefreshCacheByID(groupID, ctx); err != nil {
			log.Warnf("failed to refresh group cache for group %d: %v", groupID, err)
		}
	}

	return nil
}

func ChannelLLMList(ctx context.Context) ([]model.LLMChannel, error) {
	channels, err := ChannelList(ctx)
	if err != nil {
		return nil, err
	}
	channelIDs := make([]int, 0, len(channels))
	for _, channel := range channels {
		channelIDs = append(channelIDs, channel.ID)
	}
	bindingMap, err := SiteChannelBindingMapByChannelIDs(channelIDs, ctx)
	if err != nil {
		return nil, err
	}
	siteCache := make(map[int]*model.Site)
	accountCache := make(map[int]*model.SiteAccount)

	models := []model.LLMChannel{}
	for _, channel := range channels {
		var binding *model.SiteChannelBinding
		if item, ok := bindingMap[channel.ID]; ok {
			copy := item
			binding = &copy
		}
		siteName := ""
		siteAccountName := ""
		siteGroupKey := ""
		siteGroupName := ""
		endpointType := "openai"
		var siteID *int
		var siteAccountID *int
		if binding != nil {
			siteID = &binding.SiteID
			siteAccountID = &binding.SiteAccountID
			siteGroupKey = model.NormalizeSiteGroupKey(binding.GroupKey)
			if site, ok := siteCache[binding.SiteID]; ok {
				siteName = site.Name
			} else if site, getErr := SiteGet(binding.SiteID, ctx); getErr == nil {
				siteCache[binding.SiteID] = site
				siteName = site.Name
			}
			if account, ok := accountCache[binding.SiteAccountID]; ok {
				siteAccountName = account.Name
			} else if account, getErr := SiteAccountGet(binding.SiteAccountID, ctx); getErr == nil {
				accountCache[binding.SiteAccountID] = account
				siteAccountName = account.Name
			}
			siteGroupName = siteGroupKey
			if binding.SiteUserGroupID != nil && *binding.SiteUserGroupID > 0 {
				if account := accountCache[binding.SiteAccountID]; account != nil {
					for _, group := range account.UserGroups {
						if group.ID == *binding.SiteUserGroupID {
							siteGroupName = model.NormalizeSiteGroupName(group.GroupKey, group.Name)
							siteGroupKey = model.NormalizeSiteGroupKey(group.GroupKey)
							break
						}
					}
				}
			}
			if siteGroupName == "" {
				siteGroupName = model.NormalizeSiteGroupName(siteGroupKey, "")
			}
			switch channel.Type {
			case model2.OutboundTypeAnthropic:
				endpointType = "anthropic"
			case model2.OutboundTypeGemini:
				endpointType = "gemini"
			default:
				endpointType = "openai"
			}
		}
		modelNames := xstrings.SplitTrimCompact(",", channel.Model, channel.CustomModel)
		for _, modelName := range modelNames {
			if modelName == "" {
				continue
			}
			models = append(models, model.LLMChannel{
				Name:            modelName,
				Enabled:         channel.Enabled,
				ChannelID:       channel.ID,
				ChannelName:     channel.Name,
				SiteID:          siteID,
				SiteAccountID:   siteAccountID,
				SiteGroupKey:    siteGroupKey,
				SiteGroupName:   siteGroupName,
				SiteName:        siteName,
				SiteAccountName: siteAccountName,
				EndpointType:    endpointType,
			})
		}
	}
	return models, nil
}

func ChannelGet(id int, ctx context.Context) (*model.Channel, error) {
	channel, ok := channelCache.Get(id)
	if !ok {
		return nil, fmt.Errorf("channel not found")
	}
	normalizeChannelProxyFields(&channel)
	return &channel, nil
}

func ChannelGetByName(name string, ctx context.Context) (*model.Channel, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return nil, fmt.Errorf("channel name is empty")
	}

	channelLifecycleMu.RLock()
	defer channelLifecycleMu.RUnlock()

	var channel model.Channel
	if err := db.GetDB().WithContext(ctx).
		Preload("Keys").
		Where("name = ?", trimmed).
		First(&channel).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			channelKeyRuntimeLock.Lock()
			for id, cached := range channelCache.GetAll() {
				if cached.Name != trimmed {
					continue
				}
				deleteChannelCacheLocked(id, cached.Keys)
			}
			channelKeyRuntimeLock.Unlock()
		}
		return nil, err
	}
	if hook := testChannelAfterDBReadHook; hook != nil {
		hook()
	}

	channelKeyRuntimeLock.Lock()
	merged := replaceChannelCacheLocked(channel, true)
	channelKeyRuntimeLock.Unlock()

	return &merged, nil
}

func channelRefreshCache(ctx context.Context) error {
	channelLifecycleMu.Lock()
	defer channelLifecycleMu.Unlock()

	channels := []model.Channel{}
	if err := db.GetDB().WithContext(ctx).
		Preload("Keys").
		Find(&channels).Error; err != nil {
		log.Warnf("failed to get channels: %v", err)
		return err
	}
	channelKeyRuntimeLock.Lock()
	channelCache.Clear()
	channelKeyCache.Clear()
	channelKeyCacheNeedUpdateLock.Lock()
	channelKeyCacheNeedUpdate = make(map[int]struct{})
	channelKeyCacheNeedUpdateLock.Unlock()
	for _, channel := range channels {
		replaceChannelCacheLocked(channel, false)
	}
	channelKeyRuntimeLock.Unlock()
	return nil
}

func channelRefreshCacheByID(id int, ctx context.Context) error {
	_, err := channelRefreshCacheByIDSnapshot(id, ctx)
	return err
}

func channelRefreshCacheByIDSnapshot(id int, ctx context.Context) (*model.Channel, error) {
	channelLifecycleMu.RLock()
	defer channelLifecycleMu.RUnlock()

	var channel model.Channel
	if err := db.GetDB().WithContext(ctx).
		Preload("Keys").
		First(&channel, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			channelKeyRuntimeLock.Lock()
			deleteChannelCacheLocked(id, nil)
			channelKeyRuntimeLock.Unlock()
		}
		return nil, err
	}
	if hook := testChannelAfterDBReadHook; hook != nil {
		hook()
	}
	channelKeyRuntimeLock.Lock()
	merged := replaceChannelCacheLocked(channel, true)
	channelKeyRuntimeLock.Unlock()
	return &merged, nil
}
