package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/transformer/outbound"
	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func TestCodexWSPrewarmReplayAndConnectionOwnership(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := setupRelayTestDB(t)
	if err := op.SettingSetString(model.SettingKeyResponsesWSEnabled, "true"); err != nil {
		t.Fatal(err)
	}

	type upstreamTurn struct {
		connection int
		request    string
	}
	observed := make(chan upstreamTurn, 4)
	httpRequests := make(chan string, 1)
	var dials atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Codex-Test"); got != "same-client-header" {
			t.Errorf("upstream lost the client header: %q", got)
		}
		if r.URL.Path == "/http-only/v1/responses" {
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			httpRequests <- string(body)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\",\"extension\":{\"model\":\"provider-model\",\"large\":9007199254740993}}\n\n")
			fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_http\",\"model\":\"provider-model\",\"status\":\"completed\",\"output\":[]}}\n\n")
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		connection := int(dials.Add(1))
		for turn := 1; ; turn++ {
			_, request, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			observed <- upstreamTurn{connection: connection, request: string(request)}
			id := fmt.Sprintf("resp_upstream_%d_%d", connection, turn)
			for _, frame := range []string{
				fmt.Sprintf(`{"type":"response.created","response":{"id":%q,"model":"provider-model","output":[]}}`, id),
				`{"type":"response.output_text.delta","delta":"ok","extension":{"model":"provider-model","large":9007199254740993}}`,
				fmt.Sprintf(`{"type":"response.completed","response":{"id":%q,"model":"provider-model","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}}`, id),
			} {
				if err := conn.Write(r.Context(), websocket.MessageText, []byte(frame)); err != nil {
					return
				}
			}
		}
	}))
	defer upstream.Close()

	createGroup := func(name, basePath string) {
		t.Helper()
		channel := &model.Channel{
			Name: name + "-upstream", Type: outbound.OutboundTypeOpenAIResponse, Enabled: true,
			Model: "provider-model", WSMode: model.ChannelWSModePassthrough,
			BaseUrls: []model.BaseUrl{{URL: upstream.URL + basePath}},
			Keys:     []model.ChannelKey{{Enabled: true, ChannelKey: "test-key"}},
		}
		if err := op.ChannelCreate(channel, ctx); err != nil {
			t.Fatal(err)
		}
		group := &model.Group{
			Name: name, Mode: model.GroupModeFailover, FirstTokenTimeOut: 3,
			Items: []model.GroupItem{{ChannelID: channel.ID, ModelName: channel.Model, Priority: 1, Weight: 1}},
		}
		if err := op.GroupCreate(group, ctx); err != nil {
			t.Fatal(err)
		}
	}
	createGroup("codex-ws", "/v1")
	createGroup("codex-http", "/http-only/v1")
	key := model.APIKey{Name: "codex-test", APIKey: "codex-ws-test"}
	if err := op.APIKeyCreate(&key, ctx); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.GET("/v1/responses", func(c *gin.Context) {
		c.Set("api_key_id", key.ID)
		HandleWSResponse(c)
	})
	gateway := httptest.NewServer(router)
	defer gateway.Close()

	testCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	connect := func() *websocket.Conn {
		conn, _, err := websocket.Dial(testCtx, "ws"+strings.TrimPrefix(gateway.URL, "http")+"/v1/responses",
			&websocket.DialOptions{HTTPHeader: http.Header{"X-Codex-Test": {"same-client-header"}}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.CloseNow() })
		return conn
	}
	run := func(conn *websocket.Conn, modelName, input, previous string, warmup bool) string {
		t.Helper()
		body := map[string]any{"type": "response.create", "model": modelName, "input": input, "extension": "keep-me"}
		if previous != "" {
			body["previous_response_id"] = previous
		}
		if warmup {
			body["generate"] = false
		}
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.Write(testCtx, websocket.MessageText, payload); err != nil {
			t.Fatal(err)
		}
		for {
			_, raw, err := conn.Read(testCtx)
			if err != nil {
				t.Fatal(err)
			}
			event := gjson.ParseBytes(raw)
			switch event.Get("type").Str {
			case "error":
				t.Fatalf("unexpected error frame: %s", raw)
			case "response.output_text.delta":
				if event.Get("extension.model").Str != "provider-model" || event.Get("extension.large").Raw != "9007199254740993" {
					t.Fatalf("native extension changed: %s", raw)
				}
			case "response.completed":
				if event.Get("response.model").Str != modelName {
					t.Fatalf("incorrect downstream model: %s", raw)
				}
				return event.Get("response.id").Str
			}
		}
	}
	nextObserved := func() upstreamTurn {
		t.Helper()
		select {
		case turn := <-observed:
			return turn
		case <-testCtx.Done():
			t.Fatal("upstream turn was not observed")
			return upstreamTurn{}
		}
	}

	first := connect()
	defer first.CloseNow()
	anchor := run(first, "codex-ws", "prewarm-input", "", true)
	if anchor == "" || dials.Load() != 0 {
		t.Fatalf("prewarm should complete locally: id=%q dials=%d", anchor, dials.Load())
	}
	firstResponseID := run(first, "codex-ws", "real-turn", anchor, false)
	replay := nextObserved()
	if gjson.Get(replay.request, "previous_response_id").Exists() ||
		!strings.Contains(replay.request, "prewarm-input") || !strings.Contains(replay.request, "real-turn") {
		t.Fatalf("prewarm was not replayed as full history: %s", replay.request)
	}

	run(first, "codex-ws", "native-continuation", firstResponseID, false)
	native := nextObserved()
	if native.connection != replay.connection || gjson.Get(native.request, "previous_response_id").Str != firstResponseID {
		t.Fatalf("native continuation did not use its original socket: %+v", native)
	}

	second := connect()
	defer second.CloseNow()
	run(second, "codex-ws", "isolated-session", "", false)
	if another := nextObserved(); another.connection == replay.connection {
		t.Fatal("two incoming WebSocket sessions shared an upstream connection")
	}

	run(second, "codex-http", "http-fallback", "", false)
	select {
	case request := <-httpRequests:
		if gjson.Get(request, "extension").Str != "keep-me" || gjson.Get(request, "model").Str != "provider-model" {
			t.Fatalf("HTTP fallback changed the Responses payload: %s", request)
		}
	case <-testCtx.Done():
		t.Fatal("no HTTP fallback request was observed")
	}

	request := []byte(`{"type":"response.create","model":"codex-ws","input":"next turn"}`)
	checkStatus := func(want int) {
		t.Helper()
		if err := first.Write(testCtx, websocket.MessageText, request); err != nil {
			t.Fatal(err)
		}
		_, raw, err := first.Read(testCtx)
		if err != nil {
			t.Fatal(err)
		}
		event := gjson.ParseBytes(raw)
		if event.Get("type").Str != "error" || event.Get("status").Int() != int64(want) {
			t.Fatalf("want error %d, got %s", want, raw)
		}
	}
	key.SupportedModels = "codex-http"
	if err := op.APIKeyUpdate(&key, ctx); err != nil {
		t.Fatal(err)
	}
	checkStatus(http.StatusBadRequest)
	key.Enabled = false
	if err := op.APIKeyUpdate(&key, ctx); err != nil {
		t.Fatal(err)
	}
	checkStatus(http.StatusUnauthorized)
}
