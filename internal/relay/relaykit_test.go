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
	"github.com/bestruirui/octopus/internal/transformer/inbound"
	"github.com/bestruirui/octopus/internal/transformer/outbound"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func TestRelayKitCrossProtocol(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := setupRelayTestDB(t)
	type client struct {
		kind inbound.InboundType
		body string
		text string
		end  string
	}
	clients := []client{
		{inbound.InboundTypeOpenAIChat, `"messages":[{"role":"user","content":"hello"}]`, "choices.0.message.content", "data: [DONE]"},
		{inbound.InboundTypeOpenAIResponse, `"input":"hello"`, "output.0.content.0.text", `"type":"response.completed"`},
		{inbound.InboundTypeAnthropic, `"max_tokens":37,"messages":[{"role":"user","content":"hello"}]`, "content.0.text", "event: message_stop"},
	}

	const chat = `{"id":"chatcmpl_test","object":"chat.completion","created":42,"model":"upstream","choices":[{"index":0,"message":{"role":"assistant","content":"Hello from upstream"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":3,"total_tokens":15,"prompt_tokens_details":{"cached_tokens":7}}}`
	const chatStream = `{"id":"chatcmpl_test","object":"chat.completion.chunk","created":42,"model":"upstream","choices":[{"index":0,"delta":{"role":"assistant","content":"Hello from upstream"},"finish_reason":null}]}
{"id":"chatcmpl_test","object":"chat.completion.chunk","created":42,"model":"upstream","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}
{"id":"chatcmpl_test","object":"chat.completion.chunk","created":42,"model":"upstream","choices":[],"usage":{"prompt_tokens":12,"completion_tokens":3,"total_tokens":15,"prompt_tokens_details":{"cached_tokens":7}}}
[DONE]`
	const responses = `{"id":"resp_test","object":"response","created_at":42,"model":"upstream","status":"completed","output":[{"id":"msg_test","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Hello from upstream","annotations":[]}]}],"usage":{"input_tokens":12,"output_tokens":3,"total_tokens":15,"input_tokens_details":{"cached_tokens":7}}}`
	const responsesStream = `{"type":"response.created","response":{"id":"resp_test","object":"response","created_at":42,"model":"upstream","status":"in_progress","output":[]}}
{"type":"response.output_text.delta","item_id":"msg_test","output_index":0,"content_index":0,"delta":"Hello from upstream"}
{"type":"response.completed","response":` + responses + `}`
	const claude = `{"id":"msg_test","type":"message","role":"assistant","model":"upstream","content":[{"type":"text","text":"Hello from upstream"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"cache_read_input_tokens":7,"cache_creation_input_tokens":2,"output_tokens":3}}`
	const claudeStream = `{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"upstream","content":[],"usage":{"input_tokens":3,"cache_read_input_tokens":7,"cache_creation_input_tokens":2,"output_tokens":1}}}
{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}
{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello from upstream"}}
{"type":"content_block_stop","index":0}
{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}
{"type":"message_stop"}`
	const gemini = `{"responseId":"gemini_test","modelVersion":"upstream","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"Hello from upstream"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":3,"totalTokenCount":15,"cachedContentTokenCount":7}}`

	upstreams := []struct {
		kind outbound.OutboundType
		path string
		body string
		sse  string
	}{
		{outbound.OutboundTypeOpenAIChat, "/v1/chat/completions", chat, chatStream},
		{outbound.OutboundTypeOpenAIResponse, "/v1/responses", responses, responsesStream},
		{outbound.OutboundTypeAnthropic, "/v1/messages", claude, claudeStream},
		{outbound.OutboundTypeGemini, "/v1/models/upstream:", gemini, gemini},
	}
	for i, up := range upstreams {
		groupName := fmt.Sprintf("relaykit-probe-%d", i)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			payload, _ := io.ReadAll(r.Body)
			if !strings.HasPrefix(r.URL.Path, up.path) || !strings.Contains(string(payload), "hello") {
				t.Errorf("unexpected upstream request %s %s", r.URL.Path, payload)
			}
			if gjson.GetBytes(payload, "stream").Bool() || r.URL.Query().Get("alt") == "sse" {
				w.Header().Set("Content-Type", "text/event-stream")
				for line := range strings.SplitSeq(up.sse, "\n") {
					fmt.Fprintf(w, "data: %s\n\n", line)
				}
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, up.body)
		}))
		t.Cleanup(server.Close)
		channel := &dbmodel.Channel{
			Name: groupName, Type: up.kind, Enabled: true, Model: "upstream",
			BaseUrls: []dbmodel.BaseUrl{{URL: server.URL + "/v1"}},
			Keys:     []dbmodel.ChannelKey{{Enabled: true, ChannelKey: "test-key"}},
		}
		if err := op.ChannelCreate(channel, ctx); err != nil {
			t.Fatal(err)
		}
		group := &dbmodel.Group{Name: groupName, Mode: dbmodel.GroupModeFailover, FirstTokenTimeOut: 5}
		if err := op.GroupCreate(group, ctx); err != nil {
			t.Fatal(err)
		}
		if err := op.GroupItemAdd(&dbmodel.GroupItem{GroupID: group.ID, ChannelID: channel.ID, ModelName: "upstream", Priority: 1, Weight: 1}, ctx); err != nil {
			t.Fatal(err)
		}
		for j, in := range clients {
			if i == j {
				continue
			}
			for _, stream := range []bool{false, true} {
				t.Run(fmt.Sprintf("upstream_%d/client_%d/stream_%t", i, j, stream), func(t *testing.T) {
					payload := fmt.Sprintf(`{"model":%q,"stream":%t,%s}`, groupName, stream, in.body)
					adapter := outbound.Get(up.kind)
					request, err := inbound.Get(in.kind).TransformRequest(ctx, []byte(payload))
					if err != nil {
						t.Fatal(err)
					}
					request.Model = channel.Model
					transport, err := adapter.TransformRequest(ctx, request, channel.GetBaseUrl(), "test-key")
					if err != nil {
						t.Fatal(err)
					}
					attempt := &relayAttempt{
						relayRequest: &relayRequest{rawBody: []byte(payload), requestModel: groupName},
						channel:      channel,
					}
					if conversion := attempt.prepareRelayKit(ctx, request, transport); conversion == nil || (conversion.stream != nil) != stream {
						t.Fatal("ordinary text request did not use RelayKit")
					}
					recorder := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(recorder)
					c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(payload))
					c.Request.Header.Set("Content-Type", "application/json")
					Handler(in.kind, c)
					wire := recorder.Body.String()
					if recorder.Code != http.StatusOK {
						t.Fatalf("status %d: %s", recorder.Code, wire)
					}
					if stream {
						if !strings.Contains(wire, "Hello from upstream") || strings.Count(wire, in.end) != 1 {
							t.Fatalf("missing text or terminal event: %s", wire)
						}
						if in.kind == inbound.InboundTypeOpenAIResponse {
							var started, completed bool
							var sequence int64
							for event := range strings.SplitSeq(wire, "\n\n") {
								data := extractSSEData([]byte(event))
								if len(data) == 0 || string(data) == "[DONE]" {
									continue
								}
								if got := gjson.GetBytes(data, "sequence_number"); !got.Exists() || got.Int() != sequence {
									t.Fatalf("expected sequence_number %d: %s", sequence, data)
								}
								sequence++
								switch gjson.GetBytes(data, "type").String() {
								case "response.content_part.added":
									started = true
								case "response.output_text.delta":
									if !started {
										t.Fatalf("text arrived before its content part: %s", data)
									}
								case "response.completed":
									completed = true
									if gjson.GetBytes(data, "response.usage.input_tokens").Int() != 12 ||
										gjson.GetBytes(data, "response.usage.total_tokens").Int() != 15 ||
										gjson.GetBytes(data, "response.usage.input_tokens_details.cached_tokens").Int() != 7 {
										t.Fatalf("invalid converted Responses terminal: %s", data)
									}
								}
							}
							if !completed {
								t.Fatalf("missing top-level response.completed: %s", wire)
							}
						}
					} else if text := gjson.Get(wire, in.text).String(); text != "Hello from upstream" {
						t.Fatalf("missing converted text: %s", wire)
					}
				})
			}
		}
	}
}
