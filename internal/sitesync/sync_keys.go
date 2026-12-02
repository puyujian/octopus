package sitesync

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/bestruirui/octopus/internal/model"
)

// fillMissingSiteKeys operates on the just-fetched inventory under the account
// sync lock. Refresh once after creation so the same sync can use the new keys.
func fillMissingSiteKeys(
	ctx context.Context,
	site *model.Site,
	account *model.SiteAccount,
	groups []model.SiteUserGroup,
	tokens []model.SiteToken,
	reload func() ([]model.SiteToken, error),
) ([]model.SiteToken, map[string]string) {
	if !site.Enabled || !account.Enabled {
		return tokens, nil
	}
	disabled := make(map[string]bool)
	for _, group := range account.UserGroups {
		disabled[group.GroupKey] = group.ProjectionDisabled
	}

	usable := make(map[string]bool)
	for _, token := range mergePersistedSiteTokens(account.ID, account.Tokens, tokens, time.Now()) {
		usable[token.GroupKey] = usable[token.GroupKey] || (token.Enabled && isUsableSiteToken(token))
	}
	prefix := fmt.Sprintf("octopus-sync-%d-", account.ID)
	pending := make(map[string]bool)
	for _, token := range tokens {
		if token.Enabled && !token.UpstreamDisabled && strings.HasPrefix(token.Name, prefix) && !isUsableSiteToken(token) {
			pending[token.GroupKey] = true
		}
	}

	problems := make(map[string]string)
	created := make(map[string]bool)
	for _, group := range groups {
		key := group.GroupKey
		if group.RawPayload == "" || disabled[key] || usable[key] {
			continue
		}
		if pending[key] {
			problems[key] = "已自动创建 Key，等待取回完整密钥"
			continue
		}
		name := fmt.Sprintf("%s%d", prefix, time.Now().Unix())
		if err := createAccountTokenUpstream(ctx, site, account, key, name); err != nil {
			problems[key] = "自动创建 Key 失败：" + sanitizeSiteStatusText(err.Error())
			continue
		}
		created[key] = true
	}
	if len(created) == 0 {
		return tokens, problems
	}

	fetched, err := reload()
	if err != nil {
		for key := range created {
			problems[key] = "已自动创建 Key，刷新列表失败：" + sanitizeSiteStatusText(err.Error())
		}
		return tokens, problems
	}
	for key := range created {
		problems[key] = "已自动创建 Key，等待取回完整密钥"
	}
	for _, token := range fetched {
		if token.Enabled && isUsableSiteToken(token) {
			delete(problems, token.GroupKey)
		}
	}
	return fetched, problems
}
