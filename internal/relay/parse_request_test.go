package relay

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bestruirui/octopus/internal/conf"
	"github.com/bestruirui/octopus/internal/transformer/inbound"
	"github.com/gin-gonic/gin"
)

func TestParseRequestReturns413OnOversizeAnd400OnInvalidJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevMax := conf.AppConfig.Server.MaxBodyMB
	conf.AppConfig.Server.MaxBodyMB = 1
	t.Cleanup(func() { conf.AppConfig.Server.MaxBodyMB = prevMax })

	// 1. Oversize body (> 1 MiB) -> 413 Request Entity Too Large
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	bigBody := bytes.Repeat([]byte("a"), (1<<20)+128)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(bigBody))
	if _, _, _, err := parseRequest(inbound.InboundTypeOpenAIChat, c); err == nil {
		t.Fatal("expected error for oversized body")
	}
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize status = %d, want 413", w.Code)
	}

	// 2. Invalid JSON -> 400 Bad Request (not 500)
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{invalid json`)))
	if _, _, _, err := parseRequest(inbound.InboundTypeOpenAIChat, c2); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON status = %d, want 400", w2.Code)
	}
}
