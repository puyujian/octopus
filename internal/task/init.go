package task

import (
	"context"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/price"
	"github.com/bestruirui/octopus/internal/utils/log"
)

const (
	TaskPriceUpdate       = "price_update"
	TaskStatsSave         = "stats_save"
	TaskRelayLogSave      = "relay_log_save"
	TaskSyncLLM           = "sync_llm"
	TaskCleanLLM          = "clean_llm"
	TaskBaseUrlDelay      = "base_url_delay"
	TaskSiteSync          = "site_sync"
	TaskSiteCheckin       = "site_checkin"
	TaskWSAffinityCleanup = "ws_affinity_cleanup"
	TaskWebDAVBackup      = "webdav_backup"
)

func Init() {
	priceUpdateIntervalHours, err := op.SettingGetInt(model.SettingKeyModelInfoUpdateInterval)
	if err != nil {
		log.Errorf("failed to get model info update interval: %v", err)
		return
	}
	priceUpdateInterval := time.Duration(priceUpdateIntervalHours) * time.Hour
	// 注册价格更新任务
	RegisterContext(string(model.SettingKeyModelInfoUpdateInterval), priceUpdateInterval, true, func(ctx context.Context) {
		if err := price.UpdateLLMPrice(ctx); err != nil {
			log.Warnf("failed to update price info: %v", err)
		}
	})

	// 注册基础URL延迟任务
	RegisterContext(TaskBaseUrlDelay, 24*time.Hour, true, ChannelBaseUrlDelayTaskWithContext)

	// 注册LLM同步任务
	syncLLMIntervalHours, err := op.SettingGetInt(model.SettingKeySyncLLMInterval)
	if err != nil {
		log.Warnf("failed to get sync LLM interval: %v", err)
		return
	}
	syncLLMInterval := time.Duration(syncLLMIntervalHours) * time.Hour
	RegisterContext(string(model.SettingKeySyncLLMInterval), syncLLMInterval, true, SyncModelsTaskWithContext)

	siteSyncIntervalHours, err := op.SettingGetInt(model.SettingKeySiteSyncInterval)
	if err != nil {
		log.Warnf("failed to get site sync interval: %v", err)
		return
	}
	siteSyncInterval := time.Duration(siteSyncIntervalHours) * time.Hour
	RegisterContext(string(model.SettingKeySiteSyncInterval), siteSyncInterval, true, SiteSyncTaskWithContext)

	siteCheckinIntervalHours, err := op.SettingGetInt(model.SettingKeySiteCheckinInterval)
	if err != nil {
		log.Warnf("failed to get site checkin interval: %v", err)
		return
	}
	siteCheckinInterval := time.Duration(siteCheckinIntervalHours) * time.Hour
	RegisterContext(string(model.SettingKeySiteCheckinInterval), siteCheckinInterval, true, SiteCheckinTaskWithContext)

	// 注册统计保存任务（同时定期落盘 ChannelKey 运行时统计）
	statsSaveIntervalMinutes, err := op.SettingGetInt(model.SettingKeyStatsSaveInterval)
	if err != nil {
		log.Warnf("failed to get stats save interval: %v", err)
		return
	}
	statsSaveInterval := time.Duration(statsSaveIntervalMinutes) * time.Minute
	RegisterContext(TaskStatsSave, statsSaveInterval, false, op.StatsSaveDBTaskWithContext)

	// 注册中继日志保存与清理任务
	RegisterContext(TaskRelayLogSave, time.Hour, false, func(ctx context.Context) {
		if err := op.RelayLogSaveDBTask(ctx); err != nil {
			log.Warnf("relay log save db task failed: %v", err)
		}
	})

	RegisterContext(TaskWSAffinityCleanup, 10*time.Minute, false, func(parent context.Context) {
		ctx, cancel := context.WithTimeout(parent, 30*time.Second)
		defer cancel()
		deleted, err := op.WSResponseAffinityCleanup(ctx, time.Now())
		if err != nil {
			log.Warnf("ws response affinity cleanup failed: %v", err)
			return
		}
		if deleted > 0 {
			log.Debugf("ws response affinity cleanup removed %d expired rows", deleted)
		}
	})

	// 注册被动离群退役(POR)任务（默认间隔 2 分钟，总开关在任务内判断）
	outlierIntervalMinutes, err := op.SettingGetInt(model.SettingKeyOutlierRetireInterval)
	if err != nil || outlierIntervalMinutes <= 0 {
		outlierIntervalMinutes = 2
	}
	RegisterContext(string(model.SettingKeyOutlierRetireInterval), time.Duration(outlierIntervalMinutes)*time.Minute, false, SiteOutlierRetireTaskWithContext)

	// 注册 WebDAV 自动备份任务（间隔为 0 时不运行）
	webdavIntervalHours, err := op.SettingGetInt(model.SettingKeyWebDAVBackupInterval)
	if err != nil {
		log.Warnf("failed to get webdav backup interval: %v", err)
	} else if webdavIntervalHours > 0 {
		webdavInterval := time.Duration(webdavIntervalHours) * time.Hour
		RegisterContext(string(model.SettingKeyWebDAVBackupInterval), webdavInterval, false, WebDAVBackupTaskWithContext)
	}
}
