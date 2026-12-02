package sitesync

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
)

func publishSiteProjection(
	ctx context.Context,
	site *model.Site,
	account *model.SiteAccount,
	groups map[string]model.SiteUserGroup,
	tokens map[string][]model.SiteToken,
	active map[string]int,
) (int, error) {
	bindings, err := listChannelBindingsByAccount(ctx, account.ID)
	if err != nil {
		return 0, err
	}
	if len(bindings) == 0 {
		return 0, nil
	}

	channelIDs := make([]int, 0, len(bindings))
	var entryID int
	for _, binding := range bindings {
		channelIDs = append(channelIDs, binding.ChannelID)
		channel, err := op.ChannelGet(binding.ChannelID, ctx)
		if err != nil {
			return 0, err
		}
		if channel.SiteProjection != nil && channel.SiteProjection.EntryID == channel.ID {
			entryID = channel.ID
		}
	}
	slices.Sort(channelIDs)
	if entryID == 0 {
		var referenced model.GroupItem
		if err := db.GetDB().WithContext(ctx).Where("channel_id IN ?", channelIDs).
			Order("priority, channel_id").Limit(1).Find(&referenced).Error; err != nil {
			return 0, err
		}
		entryID = referenced.ChannelID
		if entryID == 0 {
			entryID = channelIDs[0]
		}
	}

	projection := model.SiteChannelProjection{
		EntryID: entryID,
		Name:    site.Name + "/" + account.Name,
		Models:  make(map[string][]model.SiteModelCandidate),
	}
	for bindingKey, channelID := range active {
		channel, err := op.ChannelGet(channelID, ctx)
		if err != nil {
			return 0, err
		}
		groupKey, _ := parseCompositeBindingKey(bindingKey)
		ratio := siteGroupPriceRatio(groups[groupKey])
		groupTokens := tokens[groupKey]
		restricted := slices.ContainsFunc(groupTokens, func(token model.SiteToken) bool {
			return token.Enabled && token.ModelLimits != nil
		})
		for _, name := range strings.Split(channel.Model, ",") {
			candidate := model.SiteModelCandidate{ChannelID: channelID, Ratio: ratio}
			if restricted {
				for _, token := range groupTokens {
					if !token.Enabled || !isUsableSiteToken(token) || !siteTokenAllowsModel(token, name) {
						continue
					}
					value := model.NormalizeSiteSyncTokenValueForPlatform(site.Platform, token.Token)
					for _, key := range channel.Keys {
						if key.ChannelKey == value {
							candidate.KeyIDs = append(candidate.KeyIDs, key.ID)
						}
					}
				}
				if len(candidate.KeyIDs) == 0 {
					continue
				}
			}
			projection.Models[name] = append(projection.Models[name], candidate)
		}
	}
	for _, candidates := range projection.Models {
		slices.SortFunc(candidates, func(a, b model.SiteModelCandidate) int {
			switch {
			case a.Ratio == nil && b.Ratio != nil:
				return 1
			case b.Ratio == nil && a.Ratio != nil:
				return -1
			case a.Ratio != nil && b.Ratio != nil && *a.Ratio != *b.Ratio:
				return cmp.Compare(*a.Ratio, *b.Ratio)
			default:
				return cmp.Compare(a.ChannelID, b.ChannelID)
			}
		})
	}
	if err := op.ApplySiteChannelProjection(ctx, channelIDs, projection); err != nil {
		return 0, err
	}
	entry, err := op.ChannelGet(entryID, ctx)
	if err != nil {
		return 0, err
	}
	if mode := op.EffectiveProjectedChannelAutoGroup(*entry); mode != model.AutoGroupTypeNone {
		names := make([]string, 0, len(projection.Models))
		for name := range projection.Models {
			names = append(names, name)
		}
		slices.Sort(names)
		entry.Model = strings.Join(names, ",")
		op.ChannelAutoGroupWithMode(entry, mode, ctx)
	}
	return entryID, nil
}

func siteTokenAllowsModel(token model.SiteToken, name string) bool {
	if token.ModelLimits == nil {
		return true
	}
	for _, limit := range strings.Split(*token.ModelLimits, ",") {
		if strings.TrimSpace(limit) == name {
			return true
		}
	}
	return false
}

func siteGroupPriceRatio(group model.SiteUserGroup) *float64 {
	var payload map[string]any
	if json.Unmarshal([]byte(group.RawPayload), &payload) != nil {
		return nil
	}
	for _, candidate := range groupItemCandidates(payload) {
		var items []map[string]any
		switch value := candidate.(type) {
		case map[string]any:
			if item, ok := value[group.GroupKey].(map[string]any); ok {
				items = append(items, item)
			}
		case []any:
			for _, item := range normalizeItemSlice(value) {
				if parsed, ok := parseGroupObject(item); ok && parsed.GroupKey == group.GroupKey {
					items = append(items, item)
				}
			}
		}
		for _, item := range items {
			for _, key := range []string{"ratio", "group_ratio", "rate_multiplier"} {
				ratio, err := strconv.ParseFloat(fmt.Sprint(item[key]), 64)
				if err == nil && ratio >= 0 && !math.IsInf(ratio, 0) {
					return &ratio
				}
			}
		}
	}
	return nil
}
