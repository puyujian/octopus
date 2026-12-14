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

func TestCrossProtocol(t *testing.T) {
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
		{inbound.InboundTypeAnthropic, `"max_tokens":37,"messages":[{"role":"user","content":"hello"}]`, "content.0.text", "event:message_stop"},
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
		groupName := fmt.Sprintf("conversion-probe-%d", i)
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
					recorder := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(recorder)
					c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(payload))
					c.Request.Header.Set("Content-Type", "application/json")
					Handler(in.kind, c)
					wire := recorder.Body.String()
					if recorder.Code != http.StatusOK {
						t.Fatalf("status %d: %s", recorder.Code, wire)
					}
					if up.kind == outbound.OutboundTypeAnthropic && in.kind == inbound.InboundTypeOpenAIChat {
						usage := gjson.Get(wire, "usage")
						if stream {
							for event := range strings.SplitSeq(wire, "\n\n") {
								if u := gjson.GetBytes(extractSSEData([]byte(event)), "usage"); u.IsObject() {
									usage = u
								}
							}
						}
						if usage.Get("prompt_tokens").Int() != 12 || usage.Get("total_tokens").Int() != 15 || usage.Get("prompt_tokens_details.cached_tokens").Int() != 7 {
							t.Fatalf("invalid Chat usage: %s", usage)
						}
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

func TestOpenAICustomToolConversion(t *testing.T) {
	const chatRequest = `"messages":[{"role":"user","content":"edit"},{"role":"assistant","tool_calls":[{"id":"call_0","type":"custom","custom":{"name":"apply_patch","input":"old"}}]},{"role":"tool","tool_call_id":"call_0","content":"done"}],"tools":[{"type":"custom","custom":{"name":"apply_patch","format":{"type":"grammar","grammar":{"syntax":"lark","definition":"start: /.+/"}}}},{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}],"tool_choice":{"type":"custom","custom":{"name":"apply_patch"}}`
	const responsesRequest = `"input":[{"type":"message","role":"user","content":"edit"},{"type":"custom_tool_call","call_id":"call_0","name":"apply_patch","input":"old"},{"type":"custom_tool_call_output","call_id":"call_0","output":"done"}],"tools":[{"type":"custom","name":"apply_patch","format":{"type":"grammar","syntax":"lark","definition":"start: /.+/"}},{"type":"function","name":"lookup","parameters":{"type":"object"}}],"tool_choice":{"type":"custom","name":"apply_patch"}`
	const item = `{"id":"ctc_1","call_id":"call_1","type":"custom_tool_call","name":"apply_patch","input":"patch body","status":"completed"}`
	const responses = `{"id":"resp_test","object":"response","model":"upstream","status":"completed","output":[` + item + `],"usage":{"input_tokens":12,"output_tokens":3,"total_tokens":15}}`
	const responsesStream = `{"type":"response.created","response":{"id":"resp_test","object":"response","model":"upstream","status":"in_progress","output":[]}}
{"type":"response.output_item.added","output_index":0,"item":{"id":"ctc_1","call_id":"call_1","type":"custom_tool_call","name":"apply_patch","input":"","status":"in_progress"}}
{"type":"response.custom_tool_call_input.delta","item_id":"ctc_1","output_index":0,"delta":"patch "}
{"type":"response.custom_tool_call_input.done","item_id":"ctc_1","output_index":0,"input":"patch body"}
{"type":"response.output_item.done","output_index":0,"item":` + item + `}
{"type":"response.completed","response":` + responses + `}`
	const chat = `{"id":"chatcmpl_test","object":"chat.completion","model":"upstream","choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"call_1","type":"custom","custom":{"name":"apply_patch","input":"patch body"}}]},"finish_reason":"tool_calls"}]}`
	const chatStream = `{"id":"chatcmpl_test","object":"chat.completion.chunk","model":"upstream","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"custom","custom":{"name":"apply_patch","input":"patch "}}]}}]}
{"id":"chatcmpl_test","object":"chat.completion.chunk","model":"upstream","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_2","type":"function","function":{"name":"lookup","arguments":"{}"}}]}}]}
{"id":"chatcmpl_test","object":"chat.completion.chunk","model":"upstream","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"custom":{"input":"body"}}]}}]}
{"id":"chatcmpl_test","object":"chat.completion.chunk","model":"upstream","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}
[DONE]`
	for _, tc := range []struct {
		name               string
		client             inbound.InboundType
		up                 outbound.OutboundType
		request, body, sse string
	}{
		{"chat_to_responses", inbound.InboundTypeOpenAIChat, outbound.OutboundTypeOpenAIResponse, chatRequest, responses, responsesStream},
		{"responses_to_chat", inbound.InboundTypeOpenAIResponse, outbound.OutboundTypeOpenAIChat, responsesRequest, chat, chatStream},
		{"chat_to_chat", inbound.InboundTypeOpenAIChat, outbound.OutboundTypeOpenAIChat, chatRequest, chat, chatStream},
	} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream_%t", tc.name, stream), func(t *testing.T) {
				ctx := t.Context()
				ra := relayAttempt{relayRequest: &relayRequest{inAdapter: inbound.Get(tc.client)}, outAdapter: outbound.Get(tc.up)}
				req, err := ra.inAdapter.TransformRequest(ctx, []byte(fmt.Sprintf(`{"model":"upstream","stream":%t,%s}`, stream, tc.request)))
				if err != nil {
					t.Fatal(err)
				}
				r, err := ra.outAdapter.TransformRequest(ctx, req, "http://example.test/v1", "test-key")
				if err != nil {
					t.Fatal(err)
				}
				raw, err := readOutboundRequestBody(r)
				if err != nil {
					t.Fatal(err)
				}
				check := func(path, want string) {
					t.Helper()
					if gjson.GetBytes(raw, path).String() != want {
						t.Fatalf("expected %s=%q in %s", path, want, raw)
					}
				}
				check("tools.0.type", "custom")
				check("tools.1.type", "function")
				check("tool_choice.type", "custom")
				if tc.up == outbound.OutboundTypeOpenAIChat {
					check("tools.0.custom.format.grammar.definition", "start: /.+/")
					check("tool_choice.custom.name", "apply_patch")
					check("messages.1.tool_calls.0.custom.input", "old")
					check("messages.2.tool_call_id", "call_0")
					if gjson.GetBytes(raw, "tools.0.function").Exists() {
						t.Fatalf("empty function on custom tool: %s", raw)
					}
				} else {
					check("tools.0.format.definition", "start: /.+/")
					check("tool_choice.name", "apply_patch")
					check("input.1.input", "old")
					check("input.2.type", "custom_tool_call_output")
					check("input.2.call_id", "call_0")
				}
				if !stream {
					res, err := ra.outAdapter.TransformResponse(ctx, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.body))})
					if err != nil {
						t.Fatal(err)
					}
					raw, err = ra.inAdapter.TransformResponse(ctx, res)
					if err != nil {
						t.Fatal(err)
					}
					if tc.client == inbound.InboundTypeOpenAIChat {
						check("choices.0.message.tool_calls.0.custom.input", "patch body")
						check("choices.0.message.tool_calls.0.type", "custom")
						check("choices.0.message.tool_calls.0.id", "call_1")
					} else {
						check("output.0.input", "patch body")
						check("output.0.type", "custom_tool_call")
						check("output.0.call_id", "call_1")
					}
					return
				}
				var wire strings.Builder
				for line := range strings.SplitSeq(tc.sse, "\n") {
					chunk, err := ra.transformStreamData(ctx, line)
					if err != nil {
						t.Fatal(err)
					}
					wire.Write(chunk)
				}
				var input string
				var terminal bool
				for event := range strings.SplitSeq(wire.String(), "\n\n") {
					raw = extractSSEData([]byte(event))
					if tc.client == inbound.InboundTypeOpenAIChat {
						input += gjson.GetBytes(raw, "choices.0.delta.tool_calls.0.custom.input").String()
						if gjson.GetBytes(raw, "choices.0.finish_reason").String() == "tool_calls" {
							terminal = true
						}
					} else {
						switch gjson.GetBytes(raw, "type").String() {
						case "response.custom_tool_call_input.delta":
							input += gjson.GetBytes(raw, "delta").String()
						case "response.custom_tool_call_input.done":
							check("input", "patch body")
						case "response.completed":
							terminal = true
							check("response.output.0.type", "custom_tool_call")
							check("response.output.0.call_id", "call_1")
							check("response.output.0.input", "patch body")
							check("response.output.1.name", "lookup")
						}
					}
				}
				if tc.client == inbound.InboundTypeOpenAIResponse && strings.Count(wire.String(), `"type":"response.custom_tool_call_input.done"`) != 1 {
					t.Fatalf("missing custom input completion: %s", wire.String())
				}
				if input != "patch body" || !terminal {
					t.Fatalf("invalid tool stream: %s", wire.String())
				}
				logged, err := ra.inAdapter.GetInternalResponse(ctx)
				if err != nil || logged == nil || len(logged.Choices) == 0 || len(logged.Choices[0].Message.ToolCalls) == 0 {
					t.Fatalf("missing aggregated tool call: %v", err)
				}
				if tc.client == inbound.InboundTypeOpenAIResponse && gjson.GetBytes(logged.RawResponsesOutputItems, "0.input").String() != "patch body" {
					t.Fatalf("missing replay input: %s", logged.RawResponsesOutputItems)
				}
				call := logged.Choices[0].Message.ToolCalls[0]
				if call.ID != "call_1" || call.ResponseCustomToolCall == nil || call.ResponseCustomToolCall.Input != "patch body" {
					t.Fatalf("invalid aggregated tool call: %+v", call)
				}
			})
		}
	}
}

func TestClaudeInitialContent(t *testing.T) {
	for _, kind := range []string{"text", "thinking"} {
		ra := relayAttempt{relayRequest: &relayRequest{inAdapter: inbound.Get(inbound.InboundTypeOpenAIChat)}, outAdapter: outbound.Get(outbound.OutboundTypeAnthropic)}
		data, err := ra.transformStreamData(t.Context(), fmt.Sprintf(`{"type":"content_block_start","index":0,"content_block":{"type":%q,%q:"initial content"}}`, kind, kind))
		if err != nil || strings.Count(string(data), "initial content") != 1 {
			t.Fatalf("%s start: %s (%v)", kind, data, err)
		}
	}
}
