package relay

import (
	"bytes"
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	dbpkg "github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/relay/balancer"
	"github.com/bestruirui/octopus/internal/transformer/inbound"
	transformerModel "github.com/bestruirui/octopus/internal/transformer/model"
	"github.com/bestruirui/octopus/internal/transformer/outbound"
	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"
)

func TestRelayLogTPSSetsGenerationRate(t *testing.T) {
	tests := []struct {
		name       string
		output     int
		ftut       int
		useTime    int
		want       float64
		wantAbsent bool
	}{
		{name: "generation window", output: 100, ftut: 500, useTime: 2500, want: 50},
		{name: "no first token", output: 100, useTime: 2000, want: 50},
		{name: "invalid first token falls back", output: 100, ftut: 2500, useTime: 2500, want: 40},
		{name: "no output", output: 0, useTime: 1000, wantAbsent: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := model.RelayLog{OutputTokens: tt.output, Ftut: tt.ftut, UseTime: tt.useTime}
			log.PopulateDerivedMetrics()
			if tt.wantAbsent {
				if log.TPS != nil {
					t.Fatalf("TPS = %v, want nil", *log.TPS)
				}
				return
			}
			if log.TPS == nil || *log.TPS != tt.want {
				t.Fatalf("TPS = %v, want %v", log.TPS, tt.want)
			}
		})
	}
}

func TestRelayLogTPSUsesWholeDurationWhenFTUTUnavailable(t *testing.T) {
	log := model.RelayLog{OutputTokens: 3, Ftut: -1, UseTime: 1500}
	log.PopulateDerivedMetrics()
	if log.TPS == nil || *log.TPS != 2 {
		t.Fatalf("TPS = %v, want 2", log.TPS)
	}
}

func TestRelayMetricsSetTransportRequestPayloadExtractsReasoning(t *testing.T) {
	m := NewRelayMetrics(0, "model", nil, nil)
	m.SetTransportRequestPayload([]byte(`{"reasoning":{"effort":"high"}}`), "model")
	if m.ReasoningEffort != "high" {
		t.Fatalf("ReasoningEffort = %q, want high", m.ReasoningEffort)
	}
	// Tokenization is deferred off the pre-upstream hot path until response/save.
	if m.TransportInputTokens != nil {
		t.Fatalf("expected transport token estimation to be deferred, got %v", *m.TransportInputTokens)
	}
	m.EnsureTransportInputTokens()
	if m.TransportInputTokens == nil || *m.TransportInputTokens == 0 {
		t.Fatalf("expected transport token estimate after EnsureTransportInputTokens")
	}
}

func TestRelayMetricsDeferredTokenSkipsEmbeddedBinaryAndOverridesOnRetry(t *testing.T) {
	bigB64 := strings.Repeat("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo0NTY3ODkw", 400) // ~17.6KB base64 image
	withImg := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image_url","image_url":{"url":"data:image/png;base64,` + bigB64 + `"}}]}]}`)
	smallRetry := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)

	m := NewRelayMetrics(0, "gpt-4o", withImg, nil)
	m.SetTransportRequestPayload(withImg, "gpt-4o")
	m.EnsureTransportInputTokens()
	if m.TransportInputTokens == nil {
		t.Fatal("expected token count")
	}
	// Stripping the 17.6KB base64 payload keeps token estimate tiny (< 100 tokens instead of thousands).
	if *m.TransportInputTokens > 100 {
		t.Fatalf("expected embedded binary to be stripped before counting tokens, got %d", *m.TransportInputTokens)
	}

	// A retry sending a different payload must replace the earlier estimate.
	m.SetTransportRequestPayload(smallRetry, "gpt-4o")
	if m.TransportInputTokens != nil {
		t.Fatalf("expected retry payload to reset previous token estimate")
	}
	m.SetInternalResponse(&transformerModel.InternalLLMResponse{}, "gpt-4o")
	if m.TransportInputTokens == nil || m.Stats.InputToken != int64(*m.TransportInputTokens) || *m.TransportInputTokens == 0 {
		t.Fatalf("expected retry payload fallback to populate InputToken, got transport=%v input=%d", m.TransportInputTokens, m.Stats.InputToken)
	}
}

func TestRelayLogTPSSaveCompatibility(t *testing.T) {
	start := time.Now()
	log := model.RelayLog{Time: start.Unix(), OutputTokens: 12, Ftut: 100, UseTime: 700}
	log.PopulateDerivedMetrics()
	if log.TPS == nil || *log.TPS != 20 {
		t.Fatalf("TPS = %v, want 20", log.TPS)
	}
}

// usage 完全缺失时，应使用 TransportInputTokens 兜底填充 input，output 保持 0。
func TestSetInternalResponseFallbackWhenUsageMissing(t *testing.T) {
	m := &RelayMetrics{TransportInputTokens: intPtr(123)}
	m.SetInternalResponse(&transformerModel.InternalLLMResponse{}, "test-model")

	if m.Stats.InputToken != 123 {
		t.Fatalf("input token: got %d want 123 (fallback)", m.Stats.InputToken)
	}
	if m.BillInputTokens == nil || *m.BillInputTokens != 123 {
		t.Fatalf("bill input tokens: got %v want 123", m.BillInputTokens)
	}
	if m.Stats.OutputToken != 0 {
		t.Fatalf("output token: got %d want 0", m.Stats.OutputToken)
	}
}

// usage 存在但输入侧全为 0（仅上报 output）时，input 兜底、output 保留。
func TestSetInternalResponseFallbackWhenInputZero(t *testing.T) {
	m := &RelayMetrics{TransportInputTokens: intPtr(50)}
	m.SetInternalResponse(&transformerModel.InternalLLMResponse{
		Usage: &transformerModel.Usage{PromptTokens: 0, CompletionTokens: 30},
	}, "test-model")

	if m.Stats.InputToken != 50 {
		t.Fatalf("input token: got %d want 50 (fallback)", m.Stats.InputToken)
	}
	if m.Stats.OutputToken != 30 {
		t.Fatalf("output token: got %d want 30 (preserved)", m.Stats.OutputToken)
	}
}

// 上游正常上报 input 时不触发兜底（保留真实值，而非估算值）。
func TestSetInternalResponseNoFallbackWhenInputReported(t *testing.T) {
	m := &RelayMetrics{TransportInputTokens: intPtr(999)}
	m.SetInternalResponse(&transformerModel.InternalLLMResponse{
		Usage: &transformerModel.Usage{PromptTokens: 12, CompletionTokens: 7},
	}, "test-model")

	if m.Stats.InputToken != 12 {
		t.Fatalf("input token: got %d want 12 (reported, not fallback)", m.Stats.InputToken)
	}
	if m.Stats.OutputToken != 7 {
		t.Fatalf("output token: got %d want 7", m.Stats.OutputToken)
	}
}

// 仅缓存命中（input_tokens=0 但 cache_read>0）属于已上报输入，不应被估算覆盖。
func TestSetInternalResponseNoFallbackWhenCacheOnly(t *testing.T) {
	m := &RelayMetrics{TransportInputTokens: intPtr(999)}
	m.SetInternalResponse(&transformerModel.InternalLLMResponse{
		Usage: &transformerModel.Usage{PromptTokens: 0, CacheReadInputTokens: 40, CompletionTokens: 5},
	}, "test-model")

	if m.Stats.InputToken != 0 {
		t.Fatalf("input token: got %d want 0 (cache-only is reported input)", m.Stats.InputToken)
	}
	// Subsequent idempotent FinalizeUsage must also preserve cache-only usage.
	m.FinalizeUsage("test-model")
	if m.Stats.InputToken != 0 {
		t.Fatalf("FinalizeUsage overwrote cache-only input token: got %d", m.Stats.InputToken)
	}
}

func setupRelayBillingTestDB(t *testing.T, modelName string) context.Context {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "relay-metrics-test.db")
	if err := dbpkg.InitDB("sqlite", dbPath, false); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() { _ = dbpkg.Close() })
	if err := op.InitCache(); err != nil {
		t.Fatalf("InitCache failed: %v", err)
	}
	ctx := context.Background()
	if err := op.LLMCreate(model.LLMInfo{
		Name: modelName,
		LLMPrice: model.LLMPrice{
			Input:  10.0,
			Output: 20.0,
		},
	}, ctx); err != nil {
		t.Fatalf("LLMCreate failed: %v", err)
	}
	return ctx
}

// 仅调用 SetTransportRequestPayload 后直接 SaveWithChannelStats(success=true)（从未调用
// SetInternalResponse，例如 passthrough 无法解析响应），仍必须完成兜底 token 与费用计算。
func TestRelayMetricsDirectSuccessSaveAppliesFallbackCost(t *testing.T) {
	const modelName = "test-priced-model-direct"
	ctx := setupRelayBillingTestDB(t, modelName)

	payload := []byte(`{"model":"` + modelName + `","messages":[{"role":"user","content":"hello world fallback billing test"}]}`)
	m := NewRelayMetrics(0, modelName, payload, nil)
	m.SetTransportRequestPayload(payload, modelName)

	m.SaveWithChannelStats(ctx, true, nil, nil, false)

	if m.TransportInputTokens == nil || *m.TransportInputTokens <= 0 {
		t.Fatalf("expected non-zero TransportInputTokens, got %v", m.TransportInputTokens)
	}
	if m.Stats.InputToken != int64(*m.TransportInputTokens) {
		t.Fatalf("Stats.InputToken = %d, want %d", m.Stats.InputToken, *m.TransportInputTokens)
	}
	if m.BillInputTokens == nil || *m.BillInputTokens != *m.TransportInputTokens {
		t.Fatalf("BillInputTokens = %v, want %d", m.BillInputTokens, *m.TransportInputTokens)
	}
	wantCost := float64(*m.TransportInputTokens) * 10.0 * 1e-6
	if math.Abs(m.Stats.InputCost-wantCost) > 1e-12 {
		t.Fatalf("Stats.InputCost = %g, want %g", m.Stats.InputCost, wantCost)
	}

	// Idempotency: calling FinalizeUsage again must not change token or cost.
	m.FinalizeUsage(modelName)
	if math.Abs(m.Stats.InputCost-wantCost) > 1e-12 {
		t.Fatalf("FinalizeUsage not idempotent: got %g want %g", m.Stats.InputCost, wantCost)
	}

	// Failed save must NOT charge fallback InputToken/InputCost.
	mFail := NewRelayMetrics(0, modelName, payload, nil)
	mFail.SetTransportRequestPayload(payload, modelName)
	mFail.SaveWithChannelStats(ctx, false, context.Canceled, nil, false)
	if mFail.TransportInputTokens == nil || *mFail.TransportInputTokens <= 0 {
		t.Fatalf("expected TransportInputTokens computed on failed save")
	}
	if mFail.Stats.InputToken != 0 || mFail.Stats.InputCost != 0 {
		t.Fatalf("failed request must not bill fallback input: tokens=%d cost=%g", mFail.Stats.InputToken, mFail.Stats.InputCost)
	}
}

// compact 上游返回 2xx 非标准 JSON 响应时，仍应通过 FinalizeUsage 计入请求费用与 ChannelKey.TotalCost。
func TestHandleResponsesCompactNonJSON2xxAppliesFallbackCostAndKeyTotalCost(t *testing.T) {
	const modelName = "test-priced-model-compact"
	ctx := setupRelayBillingTestDB(t, modelName)
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("plain-non-json-2xx-compact-ok"))
	}))
	defer upstream.Close()

	ch := &model.Channel{
		Name:    "compact-test-ch",
		Type:    outbound.OutboundTypeOpenAIResponse,
		Enabled: true,
		BaseUrls: []model.BaseUrl{
			{URL: upstream.URL},
		},
		Model: modelName,
		Keys: []model.ChannelKey{
			{Enabled: true, ChannelKey: "sk-compact-key", Remark: "compact"},
		},
	}
	if err := op.ChannelCreate(ch, ctx); err != nil {
		t.Fatalf("ChannelCreate failed: %v", err)
	}
	grp := &model.Group{
		Name: modelName,
		Mode: model.GroupModeRoundRobin,
		Items: []model.GroupItem{
			{ChannelID: ch.ID, ModelName: modelName, Priority: 1, Weight: 1},
		},
	}
	if err := op.GroupCreate(grp, ctx); err != nil {
		t.Fatalf("GroupCreate failed: %v", err)
	}

	reqBody := []byte(`{"model":"` + modelName + `","input":[{"role":"user","content":"compact me please with real tokens"}]}`)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", bytes.NewReader(reqBody))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("api_key_id", 1)

	HandleResponsesCompact(c)

	if w.Code != http.StatusOK {
		t.Fatalf("HandleResponsesCompact status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if w.Body.String() != "plain-non-json-2xx-compact-ok" {
		t.Fatalf("unexpected passthrough body: %q", w.Body.String())
	}

	gotCh, err := op.ChannelGet(ch.ID, ctx)
	if err != nil {
		t.Fatalf("ChannelGet failed: %v", err)
	}
	if len(gotCh.Keys) != 1 || gotCh.Keys[0].TotalCost <= 0 {
		t.Fatalf("expected ChannelKey.TotalCost > 0 after non-JSON 2xx compact fallback, got %+v", gotCh.Keys)
	}
}

func TestCloseDownstreamWSConnectionsBoundedByContextDeadline(t *testing.T) {
	ResetDownstreamWSShutdown()
	t.Cleanup(ResetDownstreamWSShutdown)

	// Server upgrades WebSocket and registers it in downstreamWSConns; client never
	// reads or sends a close frame so Close() alone would block for 5-10 seconds.
	registered := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		if !registerDownstreamWSConn(conn, cancel) {
			return
		}
		defer unregisterDownstreamWSConn(conn)
		close(registered)
		<-ctx.Done()
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer dialCancel()
	clientConn, _, err := websocket.Dial(dialCtx, wsURL, nil)
	if err != nil {
		t.Fatalf("websocket.Dial failed: %v", err)
	}
	defer clientConn.CloseNow()

	select {
	case <-registered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server WS registration")
	}

	start := time.Now()
	closeCtx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	CloseDownstreamWSConnections(closeCtx)
	elapsed := time.Since(start)

	if elapsed > 1200*time.Millisecond {
		t.Fatalf("CloseDownstreamWSConnections took %v, expected bounded completion near 250ms", elapsed)
	}
}

func TestDownstreamWSRegistrationRejectedAfterShutdownStarts(t *testing.T) {
	ResetDownstreamWSShutdown()
	t.Cleanup(ResetDownstreamWSShutdown)

	// Latch shutdown state before a late connection attempts to register.
	CloseDownstreamWSConnections(context.Background())

	var mu sync.Mutex
	var lateRegistered bool
	var lateCanceled bool
	done := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		ok := registerDownstreamWSConn(conn, cancel)
		mu.Lock()
		lateRegistered = ok
		lateCanceled = ctx.Err() != nil
		mu.Unlock()
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer dialCancel()
	clientConn, _, err := websocket.Dial(dialCtx, wsURL, nil)
	if err != nil {
		t.Fatalf("websocket.Dial failed: %v", err)
	}
	defer clientConn.CloseNow()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for late WS handler")
	}

	mu.Lock()
	reg, canc := lateRegistered, lateCanceled
	mu.Unlock()
	if reg {
		t.Fatalf("expected late WS registration to be rejected during shutdown")
	}
	if !canc {
		t.Fatalf("expected late WS context to be immediately canceled during shutdown")
	}

	// Client read must fail promptly because server closed the socket via CloseNow.
	readCtx, readCancel := context.WithTimeout(context.Background(), time.Second)
	defer readCancel()
	if _, _, readErr := clientConn.Read(readCtx); readErr == nil {
		t.Fatalf("expected client WS read to fail after server CloseNow")
	}
}

// 流式请求已写出部分输出、上游未返回 usage、随后流中断失败：
// 失败路径只能记录上游真实 usage（此处为空），绝不可套用请求侧估算费用计入 ChannelKey 或统计。
func TestPartialStreamFailureWithoutUsageDoesNotBillFallbackCost(t *testing.T) {
	const modelName = "test-priced-model-partial-fail"
	ctx := setupRelayBillingTestDB(t, modelName)
	gin.SetMode(gin.TestMode)

	// Upstream returns HTTP 200 SSE with one content chunk (no usage) followed by an error event
	// so the stream has written output to client but ultimately fails.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"model\":\"" + modelName + "\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"partial\"},\"finish_reason\":null}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"error\":{\"message\":\"upstream stream aborted\",\"type\":\"server_error\"}}\n\n"))
	}))
	defer upstream.Close()

	ch := &model.Channel{
		Name:     "partial-fail-ch",
		Type:     outbound.OutboundTypeOpenAIChat,
		Enabled:  true,
		BaseUrls: []model.BaseUrl{{URL: upstream.URL}},
		Model:    modelName,
		Keys:     []model.ChannelKey{{Enabled: true, ChannelKey: "sk-partial-fail", Remark: "pf"}},
	}
	if err := op.ChannelCreate(ch, ctx); err != nil {
		t.Fatalf("ChannelCreate failed: %v", err)
	}
	grp := &model.Group{
		Name:  modelName,
		Mode:  model.GroupModeRoundRobin,
		Items: []model.GroupItem{{ChannelID: ch.ID, ModelName: modelName, Priority: 1, Weight: 1}},
	}
	if err := op.GroupCreate(grp, ctx); err != nil {
		t.Fatalf("GroupCreate failed: %v", err)
	}

	rawBody := []byte(`{"model":"` + modelName + `","stream":true,"messages":[{"role":"user","content":"tell me a long story that will fail mid-stream"}]}`)
	inAdapter := inbound.Get(inbound.InboundTypeOpenAIChat)
	internalReq, err := inAdapter.TransformRequest(ctx, rawBody)
	if err != nil {
		t.Fatalf("TransformRequest failed: %v", err)
	}
	internalReq.Model = modelName

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(rawBody))
	c.Request.Header.Set("Content-Type", "application/json")

	metrics := NewRelayMetrics(1, modelName, rawBody, internalReq)
	iter := balancer.NewIterator(*grp, 1, modelName)
	if !iter.Next() {
		t.Fatalf("expected iterator item")
	}

	req := &relayRequest{
		c:               c,
		ctx:             ctx,
		inAdapter:       inAdapter,
		internalRequest: internalReq,
		metrics:         metrics,
		apiKeyID:        1,
		requestModel:    modelName,
		groupID:         grp.ID,
		iter:            iter,
		rawBody:         rawBody,
	}
	ra := &relayAttempt{
		relayRequest: req,
		outAdapter:   outbound.Get(outbound.OutboundTypeOpenAIChat),
		channel:      ch,
		usedKey:      ch.Keys[0],
	}

	res := ra.attempt()
	if res.Success {
		t.Fatalf("expected partial stream error attempt to fail")
	}
	if !res.Written {
		t.Fatalf("expected partial stream output to be marked Written=true")
	}

	metrics.SaveWithChannelStats(ctx, false, res.Err, iter.Attempts(), false)

	if metrics.TransportInputTokens == nil || *metrics.TransportInputTokens <= 0 {
		t.Fatalf("expected TransportInputTokens computed for diagnostic log, got %v", metrics.TransportInputTokens)
	}
	if metrics.Stats.InputToken != 0 || metrics.Stats.InputCost != 0 || metrics.Stats.OutputCost != 0 {
		t.Fatalf("partial stream failure without upstream usage must not bill fallback cost: stats=%+v", metrics.Stats)
	}

	gotCh, err := op.ChannelGet(ch.ID, ctx)
	if err != nil {
		t.Fatalf("ChannelGet failed: %v", err)
	}
	if len(gotCh.Keys) != 1 || gotCh.Keys[0].TotalCost != 0 {
		t.Fatalf("expected ChannelKey.TotalCost == 0 on partial failure without usage, got %+v", gotCh.Keys)
	}

	// Contrast: if upstream DID report real usage on a partial failure, real usage/cost is preserved.
	mReal := NewRelayMetrics(1, modelName, rawBody, internalReq)
	mReal.SetTransportRequestPayload(rawBody, modelName)
	mReal.SetObservedInternalResponse(&transformerModel.InternalLLMResponse{
		Model: modelName,
		Usage: &transformerModel.Usage{PromptTokens: 20, CompletionTokens: 10},
	}, modelName)
	mReal.SaveWithChannelStats(ctx, false, context.Canceled, nil, false)
	wantRealCost := (20.0*10.0 + 10.0*20.0) * 1e-6
	if mReal.Stats.InputToken != 20 || mReal.Stats.OutputToken != 10 || math.Abs((mReal.Stats.InputCost+mReal.Stats.OutputCost)-wantRealCost) > 1e-12 {
		t.Fatalf("expected real upstream usage preserved on partial failure, got %+v", mReal.Stats)
	}
}
