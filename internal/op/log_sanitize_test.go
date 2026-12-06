package op

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	dbpkg "github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
)

func TestSanitizeLogContentStripsProviderBase64AndKeepsValidJSON(t *testing.T) {
	bigB64 := strings.Repeat("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo0NTY3ODkw+/==", 12) // ~576 bytes

	cases := []struct {
		name  string
		input string
	}{
		{
			name:  "openai image/audio/video/application data URI",
			input: `{"model":"gpt-4o","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + bigB64 + `"}},{"type":"audio","url":"data:audio/mp3;base64,` + bigB64 + `"},{"type":"video","url":"data:video/mp4;base64,` + bigB64 + `"},{"type":"file","url":"data:application/pdf;base64,` + bigB64 + `"}]}]}`,
		},
		{
			name:  "b64_json field",
			input: `{"created":1,"data":[{"b64_json":"` + bigB64 + `","revised_prompt":"cat"}]}`,
		},
		{
			name:  "anthropic source base64 type before data",
			input: `{"model":"claude","messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/jpeg","data":"` + bigB64 + `"}}]}]}`,
		},
		{
			name:  "anthropic source base64 data before type",
			input: `{"model":"claude","messages":[{"role":"user","content":[{"type":"image","source":{"data":"` + bigB64 + `","media_type":"image/jpeg","type":"base64"}}]}]}`,
		},
		{
			name:  "gemini inline_data and inlineData",
			input: `{"contents":[{"parts":[{"inline_data":{"mime_type":"image/png","data":"` + bigB64 + `"}},{"inlineData":{"mimeType":"audio/wav","data":"` + bigB64 + `"}}]}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := SanitizeLogContent(tc.input, DefaultRelayLogMaxContentBytes)
			if !json.Valid([]byte(out)) {
				t.Fatalf("sanitized output is not valid JSON: %s", out)
			}
			if strings.Contains(out, bigB64) {
				t.Fatalf("expected base64 payload to be stripped, got: %s", out)
			}
			if !strings.Contains(out, "omitted:") {
				t.Fatalf("expected omission placeholder, got: %s", out)
			}
		})
	}
}

func TestSanitizeLogContentCapsJSONAndUTF8PlainText(t *testing.T) {
	// Oversized valid JSON (> 128 KiB) must be wrapped in valid JSON <= 128 KiB.
	largeText := strings.Repeat("你好世界hello-world-", 12000)
	rawJSON, err := json.Marshal(map[string]any{"model": "gpt-4o", "prompt": largeText})
	if err != nil {
		t.Fatal(err)
	}
	cappedJSON := SanitizeLogContent(string(rawJSON), DefaultRelayLogMaxContentBytes)
	if len(cappedJSON) > DefaultRelayLogMaxContentBytes {
		t.Fatalf("capped JSON exceeded limit: %d > %d", len(cappedJSON), DefaultRelayLogMaxContentBytes)
	}
	if !json.Valid([]byte(cappedJSON)) {
		t.Fatalf("capped JSON is invalid")
	}
	var wrapper struct {
		Truncated     bool   `json:"truncated"`
		OriginalBytes int    `json:"original_bytes"`
		Preview       string `json:"preview"`
	}
	if err := json.Unmarshal([]byte(cappedJSON), &wrapper); err != nil {
		t.Fatalf("unmarshal wrapper failed: %v", err)
	}
	if !wrapper.Truncated || wrapper.OriginalBytes != len(rawJSON) || wrapper.Preview == "" {
		t.Fatalf("unexpected wrapper: %+v", wrapper)
	}

	// Oversized plain text with multi-byte UTF-8 runes must remain valid UTF-8 and <= cap.
	plain := strings.Repeat("测", 50000)
	cappedPlain := SanitizeLogContent(plain, 1024)
	if len(cappedPlain) > 1024 {
		t.Fatalf("capped plain exceeded 1024 bytes: %d", len(cappedPlain))
	}
	if !utf8.ValidString(cappedPlain) {
		t.Fatalf("capped plain is not valid UTF-8")
	}
	if !strings.Contains(cappedPlain, "[truncated, original") {
		t.Fatalf("expected truncation marker in plain output")
	}
}

func TestRelayLogStreamTokenTTLAndAtomicConsume(t *testing.T) {
	origTTL := relayLogStreamTokenTTL
	relayLogStreamTokenTTL = 50 * time.Millisecond
	t.Cleanup(func() {
		relayLogStreamTokenTTL = origTTL
	})

	tok, err := RelayLogStreamTokenCreate()
	if err != nil {
		t.Fatalf("create token failed: %v", err)
	}

	// Concurrent consume: exactly one goroutine must win.
	const workers = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if RelayLogStreamTokenConsume(tok) {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins != 1 {
		t.Fatalf("expected exactly 1 atomic consume win, got %d", wins)
	}

	// Expired token must fail consume.
	tok2, err := RelayLogStreamTokenCreate()
	if err != nil {
		t.Fatalf("create token2 failed: %v", err)
	}
	time.Sleep(70 * time.Millisecond)
	if RelayLogStreamTokenConsume(tok2) {
		t.Fatalf("expected expired token consume to fail")
	}
}

func TestRelayLogAddBroadcastsLightCopyWhileDetailRetainsSanitizedContent(t *testing.T) {
	ctx := setupSiteOpTestDB(t)
	if err := settingRefreshCache(ctx); err != nil {
		t.Fatalf("settingRefreshCache failed: %v", err)
	}
	resetRelayLogStateForTest()

	sub := RelayLogSubscribe()
	defer RelayLogUnsubscribe(sub)

	bigB64 := strings.Repeat("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo0NTY3ODkw", 10)
	reqBody := `{"model":"gpt-4o","image":"data:image/png;base64,` + bigB64 + `"}`
	entry := model.RelayLog{
		ID:               998877,
		Time:             time.Now().Unix(),
		RequestModelName: "gpt-4o",
		RequestContent:   reqBody,
		ResponseContent:  `{"ok":true}`,
		Success:          true,
	}
	if err := RelayLogAdd(ctx, entry); err != nil {
		t.Fatalf("RelayLogAdd failed: %v", err)
	}

	select {
	case got := <-sub:
		if got.RequestContent != "" || got.ResponseContent != "" {
			t.Fatalf("expected SSE broadcast to strip content fields, got req=%q resp=%q", got.RequestContent, got.ResponseContent)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for SSE subscriber event")
	}

	detail, err := RelayLogGet(ctx, 998877)
	if err != nil {
		t.Fatalf("RelayLogGet failed: %v", err)
	}
	if detail.RequestContent == "" || strings.Contains(detail.RequestContent, bigB64) {
		t.Fatalf("expected detail to retain sanitized request content, got %q", detail.RequestContent)
	}
	if detail.ResponseContent != `{"ok":true}` {
		t.Fatalf("unexpected detail response content: %q", detail.ResponseContent)
	}
}

func TestSQLiteIncrementalVacuumOnlyRunsInIncrementalMode(t *testing.T) {
	// 1. NONE mode (default file DB): maybeIncrementalVacuumSQLite returns false.
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	if err := dbpkg.InitDB("sqlite", dbPath, false); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() { _ = dbpkg.Close() })

	ctx := context.Background()
	if ran := maybeIncrementalVacuumSQLite(ctx, dbpkg.GetDB()); ran {
		t.Fatalf("expected incremental vacuum to skip when auto_vacuum=NONE")
	}

	// 2. Switch to INCREMENTAL mode via VACUUM, insert + delete rows, verify incremental vacuum runs.
	if err := dbpkg.GetDB().Exec("PRAGMA auto_vacuum = INCREMENTAL").Error; err != nil {
		t.Fatalf("set auto_vacuum failed: %v", err)
	}
	if err := dbpkg.GetDB().Exec("VACUUM").Error; err != nil {
		t.Fatalf("vacuum failed: %v", err)
	}
	if err := settingRefreshCache(ctx); err != nil {
		t.Fatalf("settingRefreshCache failed: %v", err)
	}
	resetRelayLogStateForTest()

	payload := strings.Repeat("x", 8192)
	oldTime := time.Now().Add(-10 * 24 * time.Hour).Unix()
	batch := make([]model.RelayLog, 0, 20)
	for i := 1; i <= 20; i++ {
		batch = append(batch, model.RelayLog{
			ID:             int64(i),
			Time:           oldTime,
			RequestContent: payload,
			Success:        true,
		})
	}
	if err := dbpkg.GetDB().Create(&batch).Error; err != nil {
		t.Fatalf("seed relay logs failed: %v", err)
	}

	if err := RelayLogClear(ctx); err != nil {
		t.Fatalf("RelayLogClear failed: %v", err)
	}
	var freelist int
	if err := dbpkg.GetDB().Raw("PRAGMA freelist_count").Scan(&freelist).Error; err != nil {
		t.Fatalf("check freelist failed: %v", err)
	}
	if freelist != 0 {
		t.Fatalf("expected incremental vacuum after RelayLogClear to reclaim freelist pages, remaining=%d", freelist)
	}
}

func TestSanitizeLogContentInlineDataURIWithEscapesAndText(t *testing.T) {
	bigB64 := strings.Repeat("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo0NTY3ODkw", 8)
	input := `{"prompt":"请看图 \"示例\":\ndata:image\/png;charset=utf-8;base64,` + bigB64 + `\n请总结内容"}`

	out := SanitizeLogContent(input, DefaultRelayLogMaxContentBytes)
	if !json.Valid([]byte(out)) {
		t.Fatalf("sanitized inline data URI output is not valid JSON: %s", out)
	}
	if strings.Contains(out, bigB64) {
		t.Fatalf("expected base64 payload to be stripped")
	}
	var parsed map[string]string
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("unmarshal sanitized JSON failed: %v", err)
	}
	if !strings.Contains(parsed["prompt"], `请看图 "示例":`) ||
		!strings.Contains(parsed["prompt"], "[base64 image/png omitted:") ||
		!strings.Contains(parsed["prompt"], "请总结内容") {
		t.Fatalf("unexpected sanitized prompt: %q", parsed["prompt"])
	}
}

func TestSanitizeLogContentBoundedMemoryOnLargePayloads(t *testing.T) {
	measureTotalAlloc := func(fn func()) uint64 {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		fn()
		runtime.ReadMemStats(&after)
		if after.TotalAlloc < before.TotalAlloc {
			return 0
		}
		return after.TotalAlloc - before.TotalAlloc
	}

	// 1. ~32 MiB valid JSON containing harmless "base64" word (no binary payloads).
	// Must remain valid truncatedLogJSON <= 128 KiB with bounded heap allocations (no full copy).
	chunk := strings.Repeat("hello world discuss base64 encoding cleanly ", 64) // ~2.8 KiB
	largeHarmless := `{"model":"gpt-4o","prompt":"` + strings.Repeat(chunk, 11500) + `"}`
	if len(largeHarmless) < 30*1024*1024 {
		t.Fatalf("unexpected fixture size: %d", len(largeHarmless))
	}

	var outHarmless string
	allocHarmless := measureTotalAlloc(func() {
		outHarmless = SanitizeLogContent(largeHarmless, DefaultRelayLogMaxContentBytes)
	})
	if len(outHarmless) > DefaultRelayLogMaxContentBytes {
		t.Fatalf("harmless large JSON exceeded cap: %d", len(outHarmless))
	}
	if !json.Valid([]byte(outHarmless)) {
		t.Fatalf("harmless large JSON wrapper is not valid JSON")
	}
	var w1 truncatedLogJSON
	if err := json.Unmarshal([]byte(outHarmless), &w1); err != nil || !w1.Truncated || w1.OriginalBytes != len(largeHarmless) {
		t.Fatalf("unexpected truncated wrapper for harmless large JSON: err=%v w=%+v", err, w1)
	}
	if allocHarmless > 4*1024*1024 {
		t.Fatalf("SanitizeLogContent allocated %d bytes on 32 MiB harmless JSON (want <= 4 MiB)", allocHarmless)
	}

	// 2. Prefix text + 16 MiB embedded data URI + suffix text inside one JSON string:
	// Must sanitize to tiny valid JSON without copying/unmarshaling the 16 MiB string.
	b6416M := strings.Repeat("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo0NTY3ODkw", 380000) // ~16.7 MiB
	prefixedMedia := `{"model":"gpt-4o","prompt":"prefix note: data:image/png;base64,` + b6416M + ` suffix note"}`

	var outMedia string
	allocMedia := measureTotalAlloc(func() {
		outMedia = SanitizeLogContent(prefixedMedia, DefaultRelayLogMaxContentBytes)
	})
	if !json.Valid([]byte(outMedia)) {
		t.Fatalf("sanitized prefixed media JSON is invalid")
	}
	if strings.Contains(outMedia, `"truncated":true`) {
		t.Fatalf("expected prefixed media JSON to fit without truncation after stripping base64, got len=%d", len(outMedia))
	}
	if !strings.Contains(outMedia, "prefix note: [base64 image/png omitted:") || !strings.Contains(outMedia, "suffix note") {
		t.Fatalf("unexpected sanitized media output: %s", outMedia)
	}
	if allocMedia > 2*1024*1024 {
		t.Fatalf("SanitizeLogContent allocated %d bytes on 16 MiB prefixed data URI (want <= 2 MiB)", allocMedia)
	}

	// 3. Oversized (>128 KiB) prefix text + 8 MiB embedded data URI:
	// Must produce valid truncatedLogJSON (checking original JSON validity, not truncated preview)
	// with bounded memory.
	prefix200K := strings.Repeat("long-prefix-sentence-", 10000) // ~210 KiB
	b648M := strings.Repeat("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo0NTY3ODkw", 190000)
	oversizedPrefixed := `{"model":"gpt-4o","prompt":"` + prefix200K + ` data:image/png;base64,` + b648M + `"}`

	var outOversized string
	allocOversized := measureTotalAlloc(func() {
		outOversized = SanitizeLogContent(oversizedPrefixed, DefaultRelayLogMaxContentBytes)
	})
	if len(outOversized) > DefaultRelayLogMaxContentBytes {
		t.Fatalf("oversized prefixed JSON exceeded cap: %d", len(outOversized))
	}
	if !json.Valid([]byte(outOversized)) {
		t.Fatalf("oversized prefixed JSON must still produce valid truncated JSON")
	}
	var w3 truncatedLogJSON
	if err := json.Unmarshal([]byte(outOversized), &w3); err != nil || !w3.Truncated || w3.OriginalBytes != len(oversizedPrefixed) {
		t.Fatalf("unexpected wrapper for oversized prefixed JSON: err=%v w=%+v", err, w3)
	}
	if allocOversized > 4*1024*1024 {
		t.Fatalf("SanitizeLogContent allocated %d bytes on oversized prefixed JSON (want <= 4 MiB)", allocOversized)
	}
}

func TestSanitizeLogContentAndTokenStripCaseInsensitiveDataURI(t *testing.T) {
	b648M := strings.Repeat("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo0NTY3ODkw", 190000) // ~8.3 MiB

	jsonInput := `{"model":"gpt-4o","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"DATA:Image/PNG;Base64,` + b648M + `"}},{"type":"text","text":"hear: Data:AUDIO\/MP3;charset=utf-8;BASE64,` + b648M + ` done"}]}]}`

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	sanitized := SanitizeLogContent(jsonInput, DefaultRelayLogMaxContentBytes)
	runtime.ReadMemStats(&after)
	allocDelta := uint64(0)
	if after.TotalAlloc > before.TotalAlloc {
		allocDelta = after.TotalAlloc - before.TotalAlloc
	}

	if !json.Valid([]byte(sanitized)) {
		t.Fatalf("case-insensitive sanitized JSON is invalid: %s", sanitized)
	}
	if strings.Contains(sanitized, `"truncated":true`) {
		t.Fatalf("expected stripped JSON to fit without truncation, got len=%d", len(sanitized))
	}
	if !strings.Contains(sanitized, "[base64 image/png omitted:") || !strings.Contains(sanitized, "[base64 audio/mp3 omitted:") {
		t.Fatalf("expected uppercase/mixed-case data URIs to be stripped, got: %s", sanitized)
	}
	if allocDelta > 2*1024*1024 {
		t.Fatalf("allocated %d bytes on 16+ MiB mixed-case data URIs (want <= 2 MiB)", allocDelta)
	}

	// Token estimation stripping must also remove mixed-case data URIs so multi-MB base64 never enters BPE.
	tokenStripped := StripEmbeddedBinaryForTokenCount([]byte(jsonInput))
	if len(tokenStripped) > 1024 {
		t.Fatalf("StripEmbeddedBinaryForTokenCount left %d bytes on mixed-case data URI (want <= 1024)", len(tokenStripped))
	}
	if !strings.Contains(tokenStripped, "[base64 image/png omitted:") || !strings.Contains(tokenStripped, "[base64 audio/mp3 omitted:") {
		t.Fatalf("expected token-count strip to replace mixed-case data URIs, got: %s", tokenStripped)
	}

	// Plain text with uppercase DATA: and ;BASE64, must also be stripped.
	plainInput := "see DATA:APPLICATION/PDF;BASE64," + strings.Repeat("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo0NTY3ODkw", 8) + " end"
	plainOut := SanitizeLogContent(plainInput, DefaultRelayLogMaxContentBytes)
	if !strings.Contains(plainOut, "[base64 application/pdf omitted:") || !strings.HasSuffix(plainOut, " end") {
		t.Fatalf("unexpected plain case-insensitive strip output: %q", plainOut)
	}
}
