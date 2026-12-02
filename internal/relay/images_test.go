package relay

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	dbmodel "github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/transformer/outbound"
	"github.com/gin-gonic/gin"
)

func TestImagesHandlerPreservesUpstreamRejection(t *testing.T) {
	for _, tc := range []struct {
		status  int
		body    string
		message string
	}{
		{400, `{"detail":"GIF output is not enabled for this request."}`, "GIF output is not enabled for this request."},
		{429, `{"error":{"message":"Image rate limit exceeded"}}`, "Image rate limit exceeded"},
		{503, "Image service unavailable", "Image service unavailable"},
	} {
		for _, streaming := range []bool{false, true} {
			t.Run(fmt.Sprintf("status=%d/stream=%t", tc.status, streaming), func(t *testing.T) {
				ctx := setupRelayTestDB(t)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
				}))
				defer server.Close()
				channel := &dbmodel.Channel{Name: "images", Type: outbound.OutboundTypeAuto, Enabled: true,
					BaseUrls: []dbmodel.BaseUrl{{URL: server.URL + "/v1"}}, Model: "gpt-image-2.6",
					Keys: []dbmodel.ChannelKey{{Enabled: true, ChannelKey: "image-key"}}}
				if err := op.ChannelCreate(channel, ctx); err != nil {
					t.Fatal(err)
				}
				group := &dbmodel.Group{Name: channel.Model, Mode: dbmodel.GroupModeFailover}
				if err := op.GroupCreate(group, ctx); err != nil {
					t.Fatal(err)
				}
				if err := op.GroupItemAdd(&dbmodel.GroupItem{GroupID: group.ID, ChannelID: channel.ID, ModelName: channel.Model, Priority: 1, Weight: 1}, ctx); err != nil {
					t.Fatal(err)
				}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(fmt.Sprintf(`{"model":"gpt-image-2.6","prompt":"A teacup.","output_format":"gif","stream":%t}`, streaming)))
				c.Request.Header.Set("Content-Type", "application/json")
				ImagesHandler("/images/generations", c)
				if recorder.Code != tc.status || !strings.Contains(recorder.Body.String(), tc.message) {
					t.Fatalf("upstream rejection changed: status=%d body=%s", recorder.Code, recorder.Body.String())
				}
			})
		}
	}
}

func TestImagesHandlerFailsOverBeforeReturningError(t *testing.T) {
	ctx := setupRelayTestDB(t)
	calls := []int{0, 0}
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls[0]++
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"error":{"message":"Image service unavailable"}}`)
	}))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls[1]++
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"created":1,"data":[{"url":"https://example.com/image.png"}]}`)
	}))
	defer backup.Close()
	group := &dbmodel.Group{Name: "gpt-image-2.6", Mode: dbmodel.GroupModeFailover}
	if err := op.GroupCreate(group, ctx); err != nil {
		t.Fatal(err)
	}
	for i, server := range []*httptest.Server{primary, backup} {
		channel := &dbmodel.Channel{Name: fmt.Sprintf("images-%d", i), Type: outbound.OutboundTypeOpenAIChat, Enabled: true,
			BaseUrls: []dbmodel.BaseUrl{{URL: server.URL + "/v1"}}, Model: group.Name,
			Keys: []dbmodel.ChannelKey{{Enabled: true, ChannelKey: "image-key"}}}
		if err := op.ChannelCreate(channel, ctx); err != nil {
			t.Fatal(err)
		}
		if err := op.GroupItemAdd(&dbmodel.GroupItem{GroupID: group.ID, ChannelID: channel.ID, ModelName: channel.Model, Priority: i + 1, Weight: 1}, ctx); err != nil {
			t.Fatal(err)
		}
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-2.6","prompt":"A teacup."}`))
	c.Request.Header.Set("Content-Type", "application/json")
	ImagesHandler("/images/generations", c)
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), "https://example.com/image.png") || calls[0] != 1 || calls[1] != 1 {
		t.Fatalf("image failover failed: calls=%v status=%d body=%s", calls, recorder.Code, recorder.Body.String())
	}
}
