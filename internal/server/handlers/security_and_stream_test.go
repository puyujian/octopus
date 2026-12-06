package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dbpkg "github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/server/auth"
	"github.com/gin-gonic/gin"
)

func setupHandlerSecurityTestEnv(t *testing.T, initialPassword string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dbPath := filepath.Join(t.TempDir(), "handler-test.db")
	if err := dbpkg.InitDB("sqlite", dbPath, false); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dbpkg.Close()
		auth.SetJWTSecret("")
		adminLoginLimiter.reset()
		resetStatsCacheSummaryForTest()
	})
	if err := op.InitCache(); err != nil {
		t.Fatalf("InitCache failed: %v", err)
	}
	if initialPassword != "" {
		t.Setenv("OCTOPUS_INITIAL_PASSWORD", initialPassword)
	} else {
		t.Setenv("OCTOPUS_INITIAL_PASSWORD", "")
	}
	if err := op.UserInit(); err != nil {
		t.Fatalf("UserInit failed: %v", err)
	}
	auth.SetJWTSecret("")
	adminLoginLimiter.reset()
	resetStatsCacheSummaryForTest()
}

func TestUserInitAvoidsHardcodedAdminPassword(t *testing.T) {
	setupHandlerSecurityTestEnv(t, "")
	if err := op.UserVerify("admin", "admin"); err == nil {
		t.Fatalf("fresh installation must not accept hardcoded admin/admin password")
	}
}

func TestLoginRateLimitAndPasswordRotationInvalidatesOldJWT(t *testing.T) {
	setupHandlerSecurityTestEnv(t, "StrongInitialPass!123")

	r := gin.New()
	r.POST("/api/v1/user/login", login)
	r.POST("/api/v1/user/change-password", changePassword)

	doLogin := func(password, remoteAddr, xff string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"username": "admin", "password": password, "expire": 15})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/user/login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = remoteAddr
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 10 failures from same peer IP (even with varying forged X-Forwarded-For) trigger 429 on 11th.
	for i := 0; i < loginMaxFailuresPerIP; i++ {
		w := doLogin("wrong-pass", "203.0.113.10:12345", "198.51.100."+string(rune('1'+i)))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: got status %d, want 401", i+1, w.Code)
		}
	}
	blocked := doLogin("StrongInitialPass!123", "203.0.113.10:54321", "192.0.2.99")
	if blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("11th attempt: got status %d, want 429", blocked.Code)
	}
	if blocked.Header().Get("Retry-After") == "" {
		t.Fatalf("expected Retry-After header on 429 response")
	}

	// Different peer IP still succeeds and clears its own state.
	okResp := doLogin("StrongInitialPass!123", "203.0.113.20:11111", "")
	if okResp.Code != http.StatusOK {
		t.Fatalf("valid login from other IP failed: status=%d body=%s", okResp.Code, okResp.Body.String())
	}
	var loginPayload struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(okResp.Body.Bytes(), &loginPayload); err != nil {
		t.Fatal(err)
	}
	oldToken := loginPayload.Data.Token
	if !auth.VerifyJWTToken(oldToken) {
		t.Fatalf("expected freshly issued token to verify")
	}

	// Change password -> atomically rotates jwt_secret and invalidates oldToken.
	cpBody, _ := json.Marshal(map[string]any{
		"old_password": "StrongInitialPass!123",
		"new_password": "EvenStrongerPass!456",
	})
	cpReq := httptest.NewRequest(http.MethodPost, "/api/v1/user/change-password", bytes.NewReader(cpBody))
	cpReq.Header.Set("Content-Type", "application/json")
	cpW := httptest.NewRecorder()
	r.ServeHTTP(cpW, cpReq)
	if cpW.Code != http.StatusOK {
		t.Fatalf("changePassword failed: status=%d body=%s", cpW.Code, cpW.Body.String())
	}
	if auth.VerifyJWTToken(oldToken) {
		t.Fatalf("expected old JWT to be invalidated immediately after password change")
	}

	// Login with new password returns a valid new JWT.
	relogin := doLogin("EvenStrongerPass!456", "203.0.113.20:22222", "")
	if relogin.Code != http.StatusOK {
		t.Fatalf("relogin failed: status=%d body=%s", relogin.Code, relogin.Body.String())
	}
}

func TestStatsCacheHandlerUses30sTTL(t *testing.T) {
	setupHandlerSecurityTestEnv(t, "Pass123!")

	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.Local)
	origNow := statsCacheNowFunc
	statsCacheNowFunc = func() time.Time { return now }
	t.Cleanup(func() { statsCacheNowFunc = origNow })

	cached1 := 100
	if err := dbpkg.GetDB().Create(&model.RelayLog{
		ID:              1,
		Time:            now.Unix(),
		Success:         true,
		InputTokens:     200,
		CacheReadTokens: &cached1,
	}).Error; err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	r.GET("/api/v1/stats/cache", getStatsCache)

	fetch := func() op.CacheUsageSummary {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/stats/cache?period=1", nil)
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("stats cache status=%d body=%s", w.Code, w.Body.String())
		}
		var out struct {
			Data op.CacheUsageSummary `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Data
	}

	first := fetch()
	if first.CacheReadTokens != 100 {
		t.Fatalf("first fetch = %+v, want CacheReadTokens=100", first)
	}

	// Insert another log; within 30s TTL the cached value should be served.
	cached2 := 50
	if err := dbpkg.GetDB().Create(&model.RelayLog{
		ID:              2,
		Time:            now.Unix(),
		Success:         true,
		InputTokens:     100,
		CacheReadTokens: &cached2,
	}).Error; err != nil {
		t.Fatal(err)
	}
	second := fetch()
	if second.CacheReadTokens != 100 {
		t.Fatalf("expected cached value within TTL, got %+v", second)
	}

	// Advance past 30s TTL; fresh DB value should be loaded.
	now = now.Add(31 * time.Second)
	third := fetch()
	if third.CacheReadTokens != 150 {
		t.Fatalf("expected refreshed value after TTL, got %+v", third)
	}
}

func TestStreamLogHeartbeatAndShutdown(t *testing.T) {
	setupHandlerSecurityTestEnv(t, "Pass123!")

	origHB := streamLogHeartbeatInterval
	streamLogHeartbeatInterval = 30 * time.Millisecond
	t.Cleanup(func() {
		streamLogHeartbeatInterval = origHB
		op.ResetRelayLogShutdown()
	})
	op.ResetRelayLogShutdown()

	tok, err := op.RelayLogStreamTokenCreate()
	if err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	r.GET("/api/v1/log/stream", streamLog)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/log/stream?token="+tok, nil).WithContext(ctx)
	w := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		r.ServeHTTP(w, req)
	}()

	time.Sleep(95 * time.Millisecond)
	op.SignalRelayLogShutdown()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("streamLog did not exit promptly on shutdown signal")
	}

	body := w.Body.String()
	if !strings.Contains(body, ": connected\n\n") {
		t.Fatalf("missing initial connected comment: %q", body)
	}
	if !strings.Contains(body, ": keepalive\n\n") {
		t.Fatalf("expected periodic keepalive heartbeat during idle stream, got: %q", body)
	}
}

func TestLoginFailureLimiterEnforcesMaxTrackedCap(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	limiter := newLoginFailureLimiter(func() time.Time { return now })
	limiter.maxTracked = 3

	ips := []string{"198.51.100.1", "198.51.100.2", "198.51.100.3", "198.51.100.4", "198.51.100.5"}
	for _, ip := range ips {
		now = now.Add(time.Second) // All within the same 1-minute window.
		limiter.recordFailure(ip)
		if len(limiter.attempts) > limiter.maxTracked {
			t.Fatalf("tracked IP map exceeded cap %d: got %d", limiter.maxTracked, len(limiter.attempts))
		}
	}

	if len(limiter.attempts) != 3 {
		t.Fatalf("tracked IP count = %d, want 3", len(limiter.attempts))
	}
	if _, exists := limiter.attempts["198.51.100.1"]; exists {
		t.Fatalf("expected oldest IP 198.51.100.1 to be evicted")
	}
	if _, exists := limiter.attempts["198.51.100.2"]; exists {
		t.Fatalf("expected second-oldest IP 198.51.100.2 to be evicted")
	}
	for _, keep := range []string{"198.51.100.3", "198.51.100.4", "198.51.100.5"} {
		if _, exists := limiter.attempts[keep]; !exists {
			t.Fatalf("expected recent IP %s to remain tracked", keep)
		}
	}

	// Further failures on an existing tracked IP must still block normally without growing map.
	for i := 1; i < loginMaxFailuresPerIP; i++ {
		now = now.Add(time.Second)
		limiter.recordFailure("198.51.100.5")
	}
	if len(limiter.attempts) != 3 {
		t.Fatalf("tracked IP count changed on existing IP: %d", len(limiter.attempts))
	}
	if blocked, retryAfter := limiter.isBlocked("198.51.100.5"); !blocked || retryAfter < 1 {
		t.Fatalf("expected 198.51.100.5 to be blocked after %d failures, got blocked=%v retryAfter=%d",
			loginMaxFailuresPerIP, blocked, retryAfter)
	}
}
