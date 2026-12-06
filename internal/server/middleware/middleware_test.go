package middleware

import (
	"bytes"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/bestruirui/octopus/internal/utils/log"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

type countingFS struct {
	fs.FS
	opens atomic.Int64
}

func (c *countingFS) Open(name string) (fs.File, error) {
	c.opens.Add(1)
	return c.FS.Open(name)
}

func TestStaticMiddlewareSkipsRelayAndNonGetWithoutFSOpen(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfs := &countingFS{
		FS: fstest.MapFS{
			"index.html": {Data: []byte("<html>ok</html>")},
		},
	}

	r := gin.New()
	r.Use(StaticEmbed("/", cfs))
	r.POST("/v1/chat/completions", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	r.GET("/v1/models", func(c *gin.Context) { c.String(http.StatusOK, "models") })
	r.GET("/api/v1/stats/today", func(c *gin.Context) { c.String(http.StatusOK, "stats") })

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/v1/chat/completions"},
		{http.MethodGet, "/v1/models"},
		{http.MethodGet, "/api/v1/stats/today"},
		{http.MethodPost, "/index.html"},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewReader([]byte(`{}`)))
		r.ServeHTTP(w, req)
	}

	if got := cfs.opens.Load(); got != 0 {
		t.Fatalf("expected 0 embedded FS opens for /v1, /api, and non-GET requests, got %d", got)
	}

	// Normal GET to static asset still serves via embedded FS.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusOK || cfs.opens.Load() == 0 {
		t.Fatalf("expected static GET / to succeed and touch FS, status=%d opens=%d", w.Code, cfs.opens.Load())
	}
}

func TestLoggerMiddlewareExemptsRelayAndSSEFromSlowLog(t *testing.T) {
	gin.SetMode(gin.TestMode)

	core, recorded := observer.New(zap.DebugLevel)
	prevLogger := log.Logger
	log.Logger = zap.New(core).Sugar()
	t.Cleanup(func() { log.Logger = prevLogger })

	r := gin.New()
	r.Use(Logger(LoggerConfig{
		Enabled:       false,
		SlowThreshold: 15 * time.Millisecond,
	}))
	r.POST("/v1/chat/completions", func(c *gin.Context) {
		time.Sleep(25 * time.Millisecond)
		c.String(http.StatusOK, "ok")
	})
	r.GET("/api/v1/log/stream", func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		time.Sleep(25 * time.Millisecond)
		c.String(http.StatusOK, ": ok\n\n")
	})
	r.POST("/v1/fail", func(c *gin.Context) {
		c.String(http.StatusInternalServerError, "boom")
	})
	r.GET("/api/v1/slow-admin", func(c *gin.Context) {
		time.Sleep(25 * time.Millisecond)
		c.String(http.StatusOK, "slow")
	})

	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/log/stream", nil))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/fail", nil))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/slow-admin", nil))

	entries := recorded.All()
	if len(entries) != 2 {
		t.Fatalf("expected exactly 2 logged entries (500 + slow-admin), got %d: %+v", len(entries), entries)
	}
	if entries[0].Message != "http.request" || entries[0].ContextMap()["path"] != "/v1/fail" {
		t.Fatalf("unexpected first log entry: msg=%q ctx=%+v", entries[0].Message, entries[0].ContextMap())
	}
	if entries[1].Message != "http.slow" || entries[1].ContextMap()["path"] != "/api/v1/slow-admin" {
		t.Fatalf("unexpected second log entry: msg=%q ctx=%+v", entries[1].Message, entries[1].ContextMap())
	}
}
