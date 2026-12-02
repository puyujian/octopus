package sitesync

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/bestruirui/octopus/internal/model"
)

// Some new-api forks use page/page_size instead of p/size and omit group
// metadata from list responses. Keep one complete, enriched list for sync,
// key recovery, and the preflight that prevents duplicate key creation.
func fetchManagedTokenItems(ctx context.Context, siteRecord *model.Site, account *model.SiteAccount, accessToken string) ([]map[string]any, error) {
	var items []map[string]any
	seen := make(map[int64]struct{})
	legacyPageOffset := 1 // Older one-api implementations accept zero-based p.
	for page := 1; page <= 100; page++ {
		legacyPage := page - legacyPageOffset
		path := fmt.Sprintf("/api/token/?p=%d&size=100&page=%d&page_size=100", legacyPage, page)
		payload, err := requestJSONWithManagedAccessToken(ctx, siteRecord, http.MethodGet, buildSiteURL(siteRecord.BaseURL, path), nil, accessToken, account)
		if err != nil {
			return nil, err
		}
		if success, ok := payload["success"]; ok && !jsonBool(success) {
			return nil, fmt.Errorf("site token listing failed")
		}
		batch := parseTokenItems(payload)
		for _, item := range batch {
			id := anyToInt64(item["id"])
			if id > 0 {
				if _, exists := seen[id]; exists {
					return nil, fmt.Errorf("site token pagination repeated token %d", id)
				}
				seen[id] = struct{}{}
			}
			items = append(items, item)
		}
		metadata, _ := payload["data"].(map[string]any)
		if metadata == nil {
			metadata = payload
		}
		if anyToInt64(metadata["page"]) > 0 {
			legacyPageOffset = 0
		}
		total := anyToInt64(metadata["total"])
		if total <= int64(len(items)) {
			break
		}
		if len(batch) == 0 || page == 100 {
			return nil, fmt.Errorf("site token pagination incomplete")
		}
	}

	for _, item := range items {
		if hasManagedTokenGroup(item) {
			continue
		}
		id := anyToInt64(item["id"])
		if id <= 0 {
			continue
		}
		payload, err := requestJSONWithManagedAccessToken(ctx, siteRecord, http.MethodGet, buildSiteURL(siteRecord.BaseURL, fmt.Sprintf("/api/token/%d", id)), nil, accessToken, account)
		if err != nil {
			return nil, fmt.Errorf("failed to read group for site token %d: %w", id, err)
		}
		if success, ok := payload["success"]; ok && !jsonBool(success) {
			return nil, fmt.Errorf("site token %d detail failed", id)
		}
		detail, _ := payload["data"].(map[string]any)
		if !hasManagedTokenGroup(detail) || (anyToInt64(detail["id"]) != 0 && anyToInt64(detail["id"]) != id) {
			return nil, fmt.Errorf("site token %d detail did not return matching group metadata", id)
		}
		for _, field := range []string{"group", "token_group", "group_name"} {
			if value, ok := detail[field]; ok {
				item[field] = value
			}
		}
	}
	return items, nil
}

func hasManagedTokenGroup(item map[string]any) bool {
	for _, field := range []string{"group", "token_group", "group_name"} {
		if value, ok := item[field]; ok && value != nil {
			// An explicitly empty group denotes the default group.
			_, isString := value.(string)
			if isString || strings.TrimSpace(jsonString(value)) != "" {
				return true
			}
		}
	}
	return false
}
