package op

import (
	"context"
	"slices"
	"strings"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"gorm.io/gorm"
)

// ApplySiteChannelProjection republishes an account's model catalog and moves
// its existing references to the entry channel in the same transaction.
func ApplySiteChannelProjection(ctx context.Context, channelIDs []int, projection model.SiteChannelProjection) error {
	var groupIDs []int
	err := db.GetDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		member := model.Channel{SiteProjection: &model.SiteChannelProjection{EntryID: projection.EntryID}}
		if err := tx.Model(&model.Channel{}).Where("id IN ? AND id <> ?", channelIDs, projection.EntryID).
			Select("SiteProjection").Updates(member).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Channel{}).Where("id = ?", projection.EntryID).
			Select("SiteProjection").Updates(model.Channel{SiteProjection: &projection}).Error; err != nil {
			return err
		}

		var items []model.GroupItem
		if err := tx.Where("channel_id IN ?", channelIDs).Order("priority, id").Find(&items).Error; err != nil {
			return err
		}
		// An enabled reference takes precedence over an excluded duplicate.
		slices.SortStableFunc(items, func(a, b model.GroupItem) int {
			switch {
			case a.ExcludedAt == nil && b.ExcludedAt != nil:
				return -1
			case a.ExcludedAt != nil && b.ExcludedAt == nil:
				return 1
			default:
				return 0
			}
		})
		type modelReference struct {
			groupID int
			name    string
		}
		keep := make(map[modelReference]model.GroupItem)
		var duplicates []int
		for _, item := range items {
			ref := modelReference{item.GroupID, item.ModelName}
			if _, exists := keep[ref]; exists {
				duplicates = append(duplicates, item.ID)
				groupIDs = append(groupIDs, item.GroupID)
				continue
			}
			keep[ref] = item
		}
		if len(duplicates) > 0 {
			if err := tx.Delete(&model.GroupItem{}, duplicates).Error; err != nil {
				return err
			}
		}
		for _, item := range keep {
			if item.ChannelID == projection.EntryID {
				continue
			}
			if err := tx.Model(&item).Update("channel_id", projection.EntryID).Error; err != nil {
				return err
			}
			groupIDs = append(groupIDs, item.GroupID)
		}
		return moveSiteProjectionPresetItems(tx, channelIDs, projection.EntryID)
	})
	if err != nil {
		return err
	}
	for _, id := range channelIDs {
		if err := channelRefreshCacheByID(id, ctx); err != nil {
			return err
		}
	}
	slices.Sort(groupIDs)
	return GroupRefreshCacheByIDs(slices.Compact(groupIDs), ctx)
}

func moveSiteProjectionPresetItems(tx *gorm.DB, channelIDs []int, entryID int) error {
	var presets []model.GroupPreset
	if err := tx.Find(&presets).Error; err != nil {
		return err
	}
	for _, preset := range presets {
		positions := make(map[string]int)
		items := make([]model.GroupPresetItem, 0, len(preset.Items))
		changed := false
		for _, item := range preset.Items {
			if !slices.Contains(channelIDs, item.ChannelID) {
				items = append(items, item)
				continue
			}
			changed = changed || item.ChannelID != entryID
			item.ChannelID = entryID
			if pos, exists := positions[item.ModelName]; exists {
				current := items[pos]
				if (current.Excluded && !item.Excluded) ||
					(current.Excluded == item.Excluded && item.Priority < current.Priority) {
					items[pos] = item
				}
				changed = true
				continue
			}
			positions[item.ModelName] = len(items)
			items = append(items, item)
		}
		if changed {
			if err := tx.Model(&preset).Select("Items").Updates(model.GroupPreset{Items: items}).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func visibleSiteChannel(channel model.Channel) (model.Channel, bool) {
	projection := channel.SiteProjection
	if projection == nil {
		return channel, true
	}
	if projection.EntryID != channel.ID {
		return channel, false
	}
	names := make([]string, 0, len(projection.Models))
	channel.Enabled = false
	for name, candidates := range projection.Models {
		names = append(names, name)
		if !channel.Enabled {
			for _, candidate := range candidates {
				source, ok := channelCache.Get(candidate.ChannelID)
				if ok && source.Enabled {
					channel.Enabled = true
					break
				}
			}
		}
	}
	slices.Sort(names)
	channel.Name = projection.Name
	channel.Model = strings.Join(names, ",")
	return channel, true
}
