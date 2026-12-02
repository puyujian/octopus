package relay

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/sitesync"
	"github.com/bestruirui/octopus/internal/transformer/inbound"
	"github.com/bestruirui/octopus/internal/transformer/outbound"
	"github.com/gin-gonic/gin"
)

func TestSiteProjectionSyncAndFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := setupRelayTestDB(t)
	var created atomic.Int32
	var limited atomic.Bool
	calls := make(chan string, 8)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer sk-")
		switch {
		case r.URL.Path == "/api/token/" && r.Method == http.MethodGet:
			items := []map[string]any{
				{"id": 1, "name": "low-other", "key": "low-other", "group": "low", "status": 1, "model_limits_enabled": true, "model_limits": "low-only"},
				{"id": 2, "name": "low-shared", "key": "low-shared", "group": "low", "status": 1, "model_limits_enabled": true, "model_limits": "shared"},
				{"id": 3, "name": "high", "key": "high", "group": "high", "status": 1},
				{"id": 4, "name": "expired", "key": "expired", "group": "exclusive", "status": 3},
			}
			if created.Load() > 0 {
				items = append(items, map[string]any{"id": 5, "name": "new", "key": "new", "group": "exclusive", "status": 1})
			}
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"items": items}})
		case r.URL.Path == "/api/token/" && r.Method == http.MethodPost:
			var req map[string]any
			json.NewDecoder(r.Body).Decode(&req)
			if req["group"] != "exclusive" {
				t.Errorf("unexpected key creation for group %v", req["group"])
			}
			created.Add(1)
			fmt.Fprint(w, `{"success":true}`)
		case r.URL.Path == "/api/user_group_map":
			fmt.Fprint(w, `{"success":true,"data":{"low":{"ratio":0.25},"high":{"ratio":0.75},"exclusive":{"ratio":2}}}`)
		case r.URL.Path == "/api/user/self":
			fmt.Fprint(w, `{"success":true,"data":{"id":10}}`)
		case r.URL.Path == "/api/pricing" || r.URL.Path == "/api/available_model":
			fmt.Fprint(w, `{"success":true,"data":[]}`)
		case r.URL.Path == "/v1/models":
			switch key {
			case "low-other":
				fmt.Fprint(w, `{"data":[{"id":"low-only"}]}`)
			case "low-shared":
				fmt.Fprint(w, `{"data":[{"id":"shared"}]}`)
			case "high":
				fmt.Fprint(w, `{"data":[{"id":"shared"},{"id":"high-only"}]}`)
			case "new":
				fmt.Fprint(w, `{"data":[{"id":"exclusive-only"}]}`)
			default:
				t.Errorf("model lookup used unexpected key %q", key)
				w.WriteHeader(http.StatusUnauthorized)
			}
		case r.URL.Path == "/v1/chat/completions":
			calls <- key
			if key == "low-shared" && limited.Load() {
				w.WriteHeader(http.StatusTooManyRequests)
				fmt.Fprint(w, `{"error":{"message":"rate limited"}}`)
				return
			}
			fmt.Fprintf(w, `{"id":"chatcmpl-site","object":"chat.completion","model":"shared","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, key)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)

	site := &model.Site{Name: "Projection", Platform: model.SitePlatformNewAPI, BaseURL: upstream.URL, Enabled: true}
	if err := op.SiteCreate(site, ctx); err != nil {
		t.Fatal(err)
	}
	account := &model.SiteAccount{SiteID: site.ID, Name: "Account", Enabled: true, CredentialType: model.SiteCredentialTypeAccessToken, AccessToken: "management"}
	if err := op.SiteAccountCreate(account, ctx); err != nil {
		t.Fatal(err)
	}
	group := &model.Group{Name: "test-site-projection", Mode: model.GroupModeFailover, RetryEnabled: true, MaxRetries: 3, SessionKeepTime: 60}
	if err := op.GroupCreate(group, ctx); err != nil {
		t.Fatal(err)
	}
	var entryID int
	for i, groupKey := range []string{"high", "low"} {
		channel := &model.Channel{
			Name: groupKey, Enabled: true, Type: outbound.OutboundTypeOpenAIChat, Model: "shared",
			BaseUrls: []model.BaseUrl{{URL: upstream.URL + "/v1"}},
			Keys:     []model.ChannelKey{{Enabled: true, ChannelKey: "sk-" + groupKey}},
		}
		if err := op.ChannelCreate(channel, ctx); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			entryID = channel.ID
		}
		binding := model.SiteChannelBinding{SiteID: site.ID, SiteAccountID: account.ID, GroupKey: groupKey, ChannelID: channel.ID}
		if err := db.GetDB().WithContext(ctx).Create(&binding).Error; err != nil {
			t.Fatal(err)
		}
		if err := op.GroupItemAdd(&model.GroupItem{GroupID: group.ID, ChannelID: channel.ID, ModelName: "shared", Priority: i + 1, Weight: 1}, ctx); err != nil {
			t.Fatal(err)
		}
	}
	preset, err := op.GroupPresetCreate(group.ID, "existing", ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		result, err := sitesync.SyncAccount(ctx, account.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(result.ManagedChannels, []int{entryID}) ||
			!slices.Equal(result.Models, []string{"exclusive-only", "high-only", "low-only", "shared"}) {
			t.Fatalf("unexpected sync result %+v", result)
		}
	}
	if created.Load() != 1 {
		t.Fatalf("automatic creation count = %d, want 1", created.Load())
	}
	items, err := op.GroupItemList(group.ID, ctx)
	if err != nil || len(items) != 1 || items[0].ChannelID != entryID || items[0].Priority != 1 {
		t.Fatalf("existing route changed: %+v, %v", items, err)
	}
	var reloaded model.GroupPreset
	err = db.GetDB().WithContext(ctx).First(&reloaded, preset.ID).Error
	if err != nil || len(reloaded.Items) != 1 || reloaded.Items[0].ChannelID != entryID {
		t.Fatalf("saved route changed: %+v, %v", reloaded, err)
	}
	channels, err := op.ChannelList(ctx)
	channels = slices.DeleteFunc(channels, func(channel model.Channel) bool {
		return channel.SiteProjection == nil
	})
	if err != nil || len(channels) != 1 || channels[0].ID != entryID ||
		channels[0].Model != "exclusive-only,high-only,low-only,shared" {
		t.Fatalf("visible channels = %+v, %v", channels, err)
	}

	probe := func(expect string, keys ...string) {
		t.Helper()
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		payload := `{"model":"test-site-projection","messages":[{"role":"user","content":"hello"}]}`
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(payload))
		c.Request.Header.Set("Content-Type", "application/json")
		Handler(inbound.InboundTypeOpenAIChat, c)
		if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"content":"`+expect+`"`) {
			t.Fatalf("relay status=%d response=%s", recorder.Code, recorder.Body.String())
		}
		var attempted []string
		for len(calls) > 0 {
			attempted = append(attempted, <-calls)
		}
		if !slices.Equal(attempted, keys) {
			t.Fatalf("upstream attempts = %v, want %v", attempted, keys)
		}
	}
	probe("low-shared", "low-shared")
	limited.Store(true)
	probe("high", "low-shared", "high")
	limited.Store(false)
	probe("low-shared", "low-shared")
}
