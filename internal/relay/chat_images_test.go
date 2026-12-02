package relay

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	dbmodel "github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/transformer/inbound"
	"github.com/bestruirui/octopus/internal/transformer/outbound"
	"github.com/gin-gonic/gin"
)

func TestRelayChatImages(t *testing.T) {
	for _, channelType := range []outbound.OutboundType{outbound.OutboundTypeOpenAIChat, outbound.OutboundTypeOpenAIResponse, outbound.OutboundTypeAuto} {
		for _, streaming := range []bool{false, true} {
			t.Run(fmt.Sprintf("type=%d/stream=%t", channelType, streaming), func(t *testing.T) {
				ctx := setupRelayTestDB(t)
				calls := 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls++
					var payload map[string]any
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Error(err)
					}
					if r.URL.Path != "/v1/images/generations" || r.Header.Get("Authorization") != "Bearer image-key" {
						t.Errorf("wrong image route or credentials: %s", r.URL.Path)
					}
					if payload["model"] != "gpt-image-2.6-sunburst" || payload["prompt"] != "No text.\n\nA ceramic teacup." || payload["stream"] != false || payload["size"] != "1:1" || payload["quality"] != "high" || payload["output_format"] != "webp" {
						t.Errorf("wrong image parameters: %+v", payload)
					}
					if _, exists := payload["messages"]; exists {
						t.Error("chat messages leaked into Images request")
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"created":123,"output_format":"webp","data":[{"b64_json":"aW1hZ2U="},{"url":"https://example.com/image.webp"}],"usage":{"input_tokens":20,"input_tokens_details":{"cached_tokens":5},"output_tokens":30,"total_tokens":50}}`)
				}))
				defer server.Close()
				channelOverride := `{"quality":"low"}`
				channel := &dbmodel.Channel{Name: "images", Type: channelType, Enabled: true,
					BaseUrls: []dbmodel.BaseUrl{{URL: server.URL + "/v1"}}, Model: "gpt-image-2.6-sunburst",
					ParamOverride: &channelOverride, Keys: []dbmodel.ChannelKey{{Enabled: true, ChannelKey: "image-key"}}}
				if err := op.ChannelCreate(channel, ctx); err != nil {
					t.Fatal(err)
				}
				override := `{"quality":"high"}`
				group := &dbmodel.Group{Name: "image-alias", Mode: dbmodel.GroupModeFailover, ParamOverride: &override}
				if err := op.GroupCreate(group, ctx); err != nil {
					t.Fatal(err)
				}
				if err := op.GroupItemAdd(&dbmodel.GroupItem{GroupID: group.ID, ChannelID: channel.ID, ModelName: channel.Model, Priority: 1, Weight: 1}, ctx); err != nil {
					t.Fatal(err)
				}
				content := `"A ceramic teacup."`
				if streaming {
					content = `[{"type":"text","text":"A ceramic teacup."}]`
				}
				body := fmt.Sprintf(`{"model":"image-alias","messages":[{"role":"system","content":"No text."},{"role":"user","content":%s}],"size":"1:1","output_format":"webp","stream":%t,"stream_options":{"include_usage":true}}`, content, streaming)
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
				c.Request.Header.Set("Content-Type", "application/json")
				c.Request.Header.Set("Authorization", "Bearer client-key")
				Handler(inbound.InboundTypeOpenAIChat, c)
				result := recorder.Body.String()
				if recorder.Code != 200 || calls != 1 || !strings.Contains(result, "data:image/webp;base64,aW1hZ2U=") || !strings.Contains(result, "https://example.com/image.webp") {
					t.Fatalf("status=%d calls=%d body=%s", recorder.Code, calls, result)
				}
				if !strings.Contains(result, `"total_tokens":50`) || !strings.Contains(result, `"cached_tokens":5`) {
					t.Fatalf("usage lost: %s", result)
				}
				if streaming {
					if recorder.Header().Get("Content-Type") != "text/event-stream" || !strings.Contains(result, `"finish_reason":"stop"`) || !strings.HasSuffix(result, "data: [DONE]\n\n") || strings.Count(result, "data: ") != 4 {
						t.Fatalf("incomplete Chat stream: %s", result)
					}
				} else if !strings.Contains(result, `"object":"chat.completion"`) || !strings.Contains(result, `"message":`) {
					t.Fatalf("wrong Chat response: %s", result)
				}
			})
		}
	}
}

func TestRelayChatImagesRejectsFailedOrEmptyGeneration(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   int
	}{
		{"gif-disabled", 400, `{"detail":"GIF output is not enabled for this request."}`, 400},
		{"empty-data", 200, `{"created":1,"data":[]}`, 502},
		{"missing-image", 200, `{"created":1,"data":[{}]}`, 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := setupRelayTestDB(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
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
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-image-2.6","messages":[{"role":"user","content":"A teacup."}],"output_format":"gif"}`))
			Handler(inbound.InboundTypeOpenAIChat, c)
			if recorder.Code != tc.want || strings.Contains(recorder.Body.String(), `"finish_reason":"stop"`) {
				t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
			}
			if tc.status == 400 && !strings.Contains(recorder.Body.String(), "GIF output is not enabled for this request.") {
				t.Fatalf("upstream image error was hidden: %s", recorder.Body.String())
			}
		})
	}
}

func TestRelayChatImagesBodyTimeoutFailsOver(t *testing.T) {
	ctx := setupRelayTestDB(t)
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[`)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer primary.Close()
	backupCalls := 0
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupCalls++
		_, _ = io.WriteString(w, `{"created":1,"data":[{"url":"https://example.com/image.png"}]}`)
	}))
	defer backup.Close()
	group := &dbmodel.Group{Name: "gpt-image-2.6", Mode: dbmodel.GroupModeFailover, FirstTokenTimeOut: 1}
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
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-image-2.6","messages":[{"role":"user","content":"A teacup."}],"stream":true}`))
	start := time.Now()
	Handler(inbound.InboundTypeOpenAIChat, c)
	if backupCalls != 1 || !strings.Contains(recorder.Body.String(), "https://example.com/image.png") || !strings.HasSuffix(recorder.Body.String(), "data: [DONE]\n\n") || time.Since(start) > 5*time.Second {
		t.Fatalf("image timeout did not fail over: calls=%d body=%s", backupCalls, recorder.Body.String())
	}
}
