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
	"github.com/bestruirui/octopus/internal/relay/balancer"
	"github.com/bestruirui/octopus/internal/transformer/inbound"
	"github.com/bestruirui/octopus/internal/transformer/model"
	"github.com/bestruirui/octopus/internal/transformer/outbound"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func TestResponsesFunctionArgumentSnapshots(t *testing.T) {
	const start = `{"type":"response.created","response":{"id":"resp_1","model":"unit","status":"in_progress","output":[]}}
{"type":"response.output_item.added","output_index":1,"item":{"id":"fc_1","type":"function_call","call_id":"call_1","name":"find","arguments":""}}`
	const delta = `{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"fc_1","delta":"{\"q\":"}`
	const done = `{"type":"response.function_call_arguments.done","item_id":"fc_1","arguments":"{\"q\":\"ok\"}"}`
	const item = `{"id":"fc_1","type":"function_call","call_id":"call_1","name":"find","arguments":"{\"q\":\"ok\"}"}`
	const itemDone = `{"type":"response.output_item.done","output_index":1,"item":` + item + `}`
	const completed = `{"type":"response.completed","response":{"id":"resp_1","model":"unit","status":"completed","output":[` + item + `]}}`
	const empty = `{"type":"response.completed","response":{"id":"resp_1","model":"unit","status":"completed"}}`
	for _, tc := range []struct {
		name   string
		frames []string
	}{
		{"done only", []string{start, done, empty}},
		{"partial then repeated snapshots", []string{start, delta, done, itemDone, completed}},
		{"item snapshot", []string{start, itemDone, empty}},
		{"completed only", []string{completed}},
		{"reformatted", []string{start, done, `{"type":"response.function_call_arguments.done","output_index":1,"arguments":"{ \"q\": \"ok\" }"}`, completed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ra, recorder := newEmptyStreamTestAttempt(t, inbound.InboundTypeOpenAIChat, model.APIFormatOpenAIChatCompletion, outbound.OutboundTypeOpenAIResponse)
			ra.internalRequest.Tools = []model.Tool{{Type: "function", Function: model.Function{Name: "find"}}}
			if _, err := ra.outAdapter.TransformRequest(t.Context(), ra.internalRequest, "https://example.test/v1", "key"); err != nil {
				t.Fatal(err)
			}
			wire := "data: " + strings.ReplaceAll(strings.Join(tc.frames, "\n"), "\n", "\n\ndata: ") + "\n\n"
			if err := ra.handleStreamResponseV2(t.Context(), sseTestResponse(wire)); err != nil {
				t.Fatal(err)
			}
			var id, name, args, finish string
			for line := range strings.SplitSeq(recorder.Body.String(), "\n") {
				data := extractSSEData([]byte(line))
				choice := gjson.GetBytes(data, "choices.0")
				finish += choice.Get("finish_reason").String()
				for _, call := range choice.Get("delta.tool_calls").Array() {
					if call.Get("index").Int() != 0 {
						t.Fatalf("unexpected tool index: %s", call)
					}
					id += call.Get("id").String()
					name += call.Get("function.name").String()
					args += call.Get("function.arguments").String()
				}
			}
			if id != "call_1" || name != "find" || args != `{"q":"ok"}` || finish != "tool_calls" || strings.Count(recorder.Body.String(), "[DONE]") != 1 {
				t.Fatalf("invalid tool stream: %s", recorder.Body)
			}
		})
	}
}

func TestParallelToolsToAnthropicAndBack(t *testing.T) {
	const upstream = `{"id":"c","model":"unit","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"alpha","arguments":"{\"a\":"}}]}}]}
{"id":"c","model":"unit","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"beta","arguments":"{\"b\":"}}]}}]}
{"id":"c","model":"unit","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]}}]}
{"id":"c","model":"unit","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"2}"}}]}}]}
{"id":"c","model":"unit","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}
[DONE]`
	ra, w := newEmptyStreamTestAttempt(t, inbound.InboundTypeAnthropic, model.APIFormatAnthropicMessage, outbound.OutboundTypeOpenAIChat)
	const request = `{"model":"unit","stream":true,"max_tokens":200,"tools":[{"name":"alpha","input_schema":{"type":"object"}},{"name":"beta","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"hello"}`
	build := func(body string) []byte {
		t.Helper()
		req, err := inbound.Get(inbound.InboundTypeAnthropic).TransformRequest(t.Context(), []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		ra.internalRequest = req
		ra.outAdapter = outbound.Get(outbound.OutboundTypeOpenAIChat)
		r, err := ra.outAdapter.TransformRequest(t.Context(), req, "https://example.test/v1", "key")
		if err != nil {
			t.Fatal(err)
		}
		raw, err := readOutboundRequestBody(r)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	build(request + `]}`)
	if err := ra.handleStreamResponseV2(t.Context(), sseTestResponse("data: "+strings.ReplaceAll(upstream, "\n", "\n\ndata: ")+"\n\n")); err != nil {
		t.Fatal(err)
	}
	var blocks []string
	var id, name, args, stop string
	for line := range strings.SplitSeq(w.Body.String(), "\n") {
		event := gjson.ParseBytes(extractSSEData([]byte(line)))
		if strings.HasPrefix(event.Get("type").String(), "content_block_") && event.Get("index").Int() != int64(len(blocks)) {
			t.Fatalf("non-contiguous tool block: %s", event)
		}
		switch event.Get("type").String() {
		case "content_block_start":
			id, name, args = event.Get("content_block.id").String(), event.Get("content_block.name").String(), ""
		case "content_block_delta":
			args += event.Get("delta.partial_json").String()
		case "content_block_stop":
			blocks = append(blocks, fmt.Sprintf(`{"type":"tool_use","id":%q,"name":%q,"input":%s}`, id, name, args))
		case "message_delta":
			stop = event.Get("delta.stop_reason").String()
		}
	}
	if len(blocks) != 2 || stop != "tool_use" || strings.Count(w.Body.String(), "event:message_stop") != 1 {
		t.Fatalf("bad termination: %s", w.Body)
	}
	next := build(request + `,{"role":"assistant","content":[` + strings.Join(blocks, ",") + `]}, {"role":"user","content":[{"type":"tool_result","tool_use_id":"call_a","content":"first"},{"type":"tool_result","tool_use_id":"call_b","content":"second"}]}]}`)
	for path, want := range map[string]string{
		"messages.1.tool_calls.0.id": "call_a", "messages.1.tool_calls.0.function.name": "alpha", "messages.1.tool_calls.0.function.arguments": `{"a":1}`,
		"messages.1.tool_calls.1.id": "call_b", "messages.1.tool_calls.1.function.name": "beta", "messages.1.tool_calls.1.function.arguments": `{"b":2}`,
		"messages.2.tool_call_id": "call_a", "messages.2.content": "first", "messages.3.tool_call_id": "call_b", "messages.3.content": "second",
	} {
		if gjson.GetBytes(next, path).String() != want {
			t.Fatalf("%s: expected %s, got %s", path, want, next)
		}
	}
}

func TestToolCompatibleChannelSelection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := setupRelayTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/responses" || gjson.GetBytes(body, "tools.0.type").String() != "web_search" || gjson.GetBytes(body, "tools.1.name").String() != "apply_patch" {
			t.Errorf("unexpected upstream request: %s %s", r.URL.Path, body)
		}
		if gjson.GetBytes(body, "model").String() == "gpt-5-auto" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"resp_test","object":"response","status":"completed","model":"unit","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`)
	}))
	defer server.Close()
	group := dbmodel.Group{Name: "mixed-tools", Mode: dbmodel.GroupModeFailover}
	if err := op.GroupCreate(&group, ctx); err != nil {
		t.Fatal(err)
	}
	add := func(kind outbound.OutboundType) {
		t.Helper()
		ch := &dbmodel.Channel{Name: fmt.Sprintf("tools-%d", kind), Type: kind, Enabled: true, Model: "unit", BaseUrls: []dbmodel.BaseUrl{{URL: server.URL + "/v1"}}, Keys: []dbmodel.ChannelKey{{Enabled: true, ChannelKey: "test-key"}}}
		if kind == outbound.OutboundTypeAuto {
			ch.Model = "gpt-5-auto"
			ch.ModelRoutes.FallbackType = outbound.OutboundTypeOpenAIChat
		}
		if err := op.ChannelCreate(ch, ctx); err != nil {
			t.Fatal(err)
		}
		item := dbmodel.GroupItem{GroupID: group.ID, ChannelID: ch.ID, ModelName: ch.Model, Priority: len(group.Items) + 1, Weight: 1}
		if err := op.GroupItemAdd(&item, ctx); err != nil {
			t.Fatal(err)
		}
		group.Items = append(group.Items, item)
	}
	const payload = `{"model":"mixed-tools","input":"hello","tools":[{"type":"web_search"},{"type":"custom","name":"apply_patch","format":{"type":"text"}}]}`
	send := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(payload))
		c.Request.Header.Set("Content-Type", "application/json")
		Handler(inbound.InboundTypeOpenAIResponse, c)
		return w
	}
	add(outbound.OutboundTypeOpenAIChat)
	if w := send(); w.Code != 400 || !strings.Contains(w.Body.String(), "web_search") {
		t.Fatalf("missing search incompatibility: %d %s", w.Code, w.Body)
	}
	add(outbound.OutboundTypeAnthropic)
	add(outbound.OutboundTypeGemini)
	req, err := inbound.Get(inbound.InboundTypeOpenAIResponse).TransformRequest(ctx, []byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	ws := runWSRelay(ctx, &relayRequest{internalRequest: req, iter: balancer.NewIterator(group, 1, group.Name)}, &group)
	if ws.PublicError == nil || ws.PublicError.Code != "unsupported_tool" || !strings.Contains(ws.PublicError.Message, "custom") {
		t.Fatalf("wrong WS error: %+v", ws)
	}
	// A 404 on the auto channel must not trigger a lossy Chat retry.
	add(outbound.OutboundTypeAuto)
	if w := send(); w.Code == 200 || w.Code == 400 {
		t.Fatalf("expected upstream failure without Chat fallback: %d %s", w.Code, w.Body)
	}
	add(outbound.OutboundTypeOpenAIResponse)
	if w := send(); w.Code != 200 || !strings.Contains(w.Body.String(), "resp_test") {
		t.Fatalf("expected native Responses channel: %d %s", w.Code, w.Body)
	}
}

func TestResponsesLateFunctionNameToAnthropic(t *testing.T) {
	ra, w := newEmptyStreamTestAttempt(t, inbound.InboundTypeAnthropic, model.APIFormatAnthropicMessage, outbound.OutboundTypeOpenAIResponse)
	const upstream = `{"type":"response.created","response":{"id":"resp_1","model":"unit","status":"in_progress","output":[]}}
{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1"}}
{"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"{\"n\":1}"}
{"type":"response.function_call_arguments.done","item_id":"fc_1","name":"find","arguments":"{\"n\":1}"}
{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[]}}`
	if err := ra.handleStreamResponseV2(t.Context(), sseTestResponse("data: "+strings.ReplaceAll(upstream, "\n", "\n\ndata: ")+"\n\n")); err != nil {
		t.Fatal(err)
	}
	wire := w.Body.String()
	for _, part := range []string{`"name":"find"`, `"id":"call_1"`, `"partial_json":"{\"n\":1}"`, "event:content_block_start", "event:message_stop"} {
		if strings.Count(wire, part) != 1 {
			t.Fatalf("expected exactly one %s in %s", part, wire)
		}
	}
}

func TestResponsesConflictingArguments(t *testing.T) {
	ra, _ := newEmptyStreamTestAttempt(t, inbound.InboundTypeOpenAIChat, model.APIFormatOpenAIChatCompletion, outbound.OutboundTypeOpenAIResponse)
	for _, frame := range []string{
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"find"}}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"{\"n\":9007199254740992}"}`,
	} {
		if _, err := ra.transformStreamData(t.Context(), frame); err != nil {
			t.Fatal(err)
		}
	}
	_, err := ra.transformStreamData(t.Context(), `{"type":"response.function_call_arguments.done","item_id":"fc_1","arguments":"{\"n\":9007199254740993}"}`)
	if err == nil || !strings.Contains(err.Error(), "arguments mismatch") {
		t.Fatalf("expected mismatched arguments error, got %v", err)
	}
}

func TestToolConversionPreservesOrRejects(t *testing.T) {
	for _, tc := range []struct {
		name, tool string
		target     outbound.OutboundType
		path       string
	}{
		{"custom to Claude", `{"type":"custom","name":"apply_patch"}`, outbound.OutboundTypeAnthropic, ""},
		{"custom to Gemini", `{"type":"custom","name":"apply_patch"}`, outbound.OutboundTypeGemini, ""},
		{"search to Chat", `{"type":"web_search"}`, outbound.OutboundTypeOpenAIChat, ""},
		{"search to Gemini", `{"type":"web_search"}`, outbound.OutboundTypeGemini, "tools.0.googleSearch"},
		{"search to Claude", `{"type":"web_search"}`, outbound.OutboundTypeAnthropic, "tools.0.name"},
		{"offline to Gemini", `{"type":"web_search","external_web_access":false}`, outbound.OutboundTypeGemini, ""},
		{"domain to Gemini", `{"type":"web_search","filters":{"allowed_domains":["example.org"]}}`, outbound.OutboundTypeGemini, ""},
		{"image to Chat", `{"type":"image_generation"}`, outbound.OutboundTypeOpenAIChat, ""},
		{"image to Claude", `{"type":"image_generation"}`, outbound.OutboundTypeAnthropic, ""},
		{"image to Gemini", `{"type":"image_generation"}`, outbound.OutboundTypeGemini, ""},
		{"image to Responses", `{"type":"image_generation"}`, outbound.OutboundTypeOpenAIResponse, "tools.0.type"},
		{"function named web_search", `{"type":"function","name":"web_search","parameters":{"type":"object"}}`, outbound.OutboundTypeOpenAIChat, "tools.0.function.name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			req, err := inbound.Get(inbound.InboundTypeOpenAIResponse).TransformRequest(ctx, []byte(`{"model":"unit","input":"hello","tools":[`+tc.tool+`]}`))
			if err != nil {
				t.Fatal(err)
			}
			routeErr := tc.target.ValidateTools(req)
			up, err := outbound.Get(tc.target).TransformRequest(ctx, req, "https://example.test/v1", "key")
			if tc.path == "" {
				if routeErr == nil || err == nil || !strings.Contains(err.Error(), gjson.Get(tc.tool, "type").String()) {
					t.Fatalf("missing compatibility error: route=%v adapter=%v", routeErr, err)
				}
				return
			}
			if routeErr != nil || err != nil {
				t.Fatalf("route=%v adapter=%v", routeErr, err)
			}
			raw, err := readOutboundRequestBody(up)
			if err != nil || !gjson.GetBytes(raw, tc.path).Exists() {
				t.Fatalf("missing %s: %s %v", tc.path, raw, err)
			}
		})
	}
}
