package openai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bestruirui/octopus/internal/transformer/model"
)

func TestValidateReasoningEffort(t *testing.T) {
	cases := map[string]string{
		"minimal": "minimal",
		"low":     "low",
		"medium":  "medium",
		"high":    "high",
		"max":     "max",
		"":        "",
		"turbo":   "",
		"ultra":   "",
		"MEDIUM":  "", // case-sensitive whitelist
		" low":    "",
	}
	for in, want := range cases {
		if got := validateReasoningEffort(in); got != want {
			t.Errorf("validateReasoningEffort(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidateReasoningSummary(t *testing.T) {
	cases := map[string]string{
		"auto":     "auto",
		"concise":  "concise",
		"detailed": "detailed",
		"":         "",
		"brief":    "",
		"verbose":  "",
		"Auto":     "",
	}
	for in, want := range cases {
		if got := validateReasoningSummary(in); got != want {
			t.Errorf("validateReasoningSummary(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResponsesTerminalEvent(t *testing.T) {
	cases := []struct {
		finish     string
		wantEvent  string
		wantStatus string
	}{
		{"stop", "response.completed", "completed"},
		{"tool_calls", "response.completed", "completed"},
		{"length", "response.incomplete", "incomplete"},
		{"pause_turn", "response.incomplete", "incomplete"},
		{"error", "response.failed", "failed"},
		{"malformed_function_call", "response.failed", "failed"},
		{"safety", "response.failed", "failed"},
		{"recitation", "response.failed", "failed"},
		{"content_filter", "response.failed", "failed"},
		{"refusal", "response.failed", "failed"},
		{"prohibited_content", "response.failed", "failed"},
		{"spii", "response.failed", "failed"},
		{"image_safety", "response.failed", "failed"},
		{"", "response.completed", "completed"},
	}
	for _, tc := range cases {
		gotEvent, gotStatus := responsesTerminalEvent(tc.finish)
		if gotEvent != tc.wantEvent || gotStatus != tc.wantStatus {
			t.Errorf("responsesTerminalEvent(%q) = (%q, %q), want (%q, %q)",
				tc.finish, gotEvent, gotStatus, tc.wantEvent, tc.wantStatus)
		}
	}
}


func TestCompleteStreamResponseContentFilterPopulatesError(t *testing.T) {
	in := &ResponseInbound{}
	// Emit a reasoning delta, then finish with content_filter and [DONE].
	events := []model.StreamEvent{
		{Kind: model.StreamEventKindMessageStart, ID: "chatcmpl-cf", Model: "deepseek-v4.1-flash"},
		{Kind: model.StreamEventKindThinkingDelta, Delta: &model.StreamDelta{Thinking: "checking..."}},
		{Kind: model.StreamEventKindMessageStop, StopReason: model.FinishReasonContentFilter},
		{Kind: model.StreamEventKindDone},
	}
	out, err := in.TransformStreamEvents(context.Background(), events)
	if err != nil {
		t.Fatalf("TransformStreamEvents error: %v", err)
	}
	wire := string(out)
	if !strings.Contains(wire, `"type":"response.failed"`) {
		t.Fatalf("expected response.failed event, got: %s", wire)
	}
	if !strings.Contains(wire, `"code":"content_filter"`) {
		t.Fatalf("expected error.code=content_filter in response.failed, got: %s", wire)
	}
	if strings.Contains(wire, `"type":"response.completed"`) {
		t.Fatalf("unexpected response.completed on content_filter: %s", wire)
	}
}

func TestConvertToResponsesAPIResponseContentFilterPopulatesError(t *testing.T) {
	reason := "content_filter"
	content := "Sorry, I can't respond to this question."
	resp := convertToResponsesAPIResponse(&model.InternalLLMResponse{
		ID:    "chatcmpl-cf-nonstream",
		Model: "deepseek-v4.1-flash",
		Choices: []model.Choice{
			{
				Index:        0,
				FinishReason: &reason,
				Message: &model.Message{
					Role:    "assistant",
					Content: model.MessageContent{Content: &content},
				},
			},
		},
	})
	if resp.Status == nil || *resp.Status != "failed" {
		t.Fatalf("status=%v, want failed", resp.Status)
	}
	if resp.Error == nil || resp.Error.Code != "content_filter" || !strings.Contains(resp.Error.Message, "content_filter") {
		b, _ := json.Marshal(resp)
		t.Fatalf("expected content_filter error details, got: %s", b)
	}
}

func TestResponseInboundResetForRetry(t *testing.T) {
	trunc := "auto"
	in := &ResponseInbound{
		hasResponseCreated: true,
		hasFinished:        true,
		responseCompleted:  true,
		finalFinishReason:  "content_filter",
		truncation:         &trunc,
		sequenceNumber:     7,
	}
	in.ResetForRetry()
	if in.hasResponseCreated || in.hasFinished || in.responseCompleted || in.finalFinishReason != "" || in.sequenceNumber != 0 {
		t.Fatalf("ResetForRetry left stale stream state: %+v", in)
	}
	if in.truncation == nil || *in.truncation != "auto" {
		t.Fatalf("ResetForRetry lost truncation option: %v", in.truncation)
	}
}

func TestResponseInboundExactRefusalTextTriggersFailedEvent(t *testing.T) {
	t.Run("exact_refusal_even_with_stop_finish_reason", func(t *testing.T) {
		in := &ResponseInbound{}
		events := []model.StreamEvent{
			{Kind: model.StreamEventKindMessageStart, ID: "chatcmpl-refusal", Model: "deepseek-v4.1-flash"},
			{Kind: model.StreamEventKindThinkingDelta, Delta: &model.StreamDelta{Thinking: "analyzing proxy config..."}},
			{Kind: model.StreamEventKindTextDelta, Delta: &model.StreamDelta{Text: "\nSorry, I can't respond to this question.\n"}},
			{Kind: model.StreamEventKindMessageStop, StopReason: model.FinishReasonStop},
			{Kind: model.StreamEventKindDone},
		}
		out, err := in.TransformStreamEvents(context.Background(), events)
		if err != nil {
			t.Fatalf("TransformStreamEvents error: %v", err)
		}
		wire := string(out)
		if !strings.Contains(wire, `"type":"response.failed"`) {
			t.Fatalf("expected response.failed for exact refusal text, got: %s", wire)
		}
		if !strings.Contains(wire, `"code":"content_filter"`) || !strings.Contains(wire, "please retry your request") {
			t.Fatalf("expected retryable content_filter error details, got: %s", wire)
		}
	})

	t.Run("discussion_mentioning_refusal_is_not_blocked", func(t *testing.T) {
		in := &ResponseInbound{}
		events := []model.StreamEvent{
			{Kind: model.StreamEventKindMessageStart, ID: "chatcmpl-normal", Model: "deepseek-v4.1-flash"},
			{Kind: model.StreamEventKindTextDelta, Delta: &model.StreamDelta{Text: "When upstream returns Sorry, I can't respond to this question., switch channels."}},
			{Kind: model.StreamEventKindMessageStop, StopReason: model.FinishReasonStop},
			{Kind: model.StreamEventKindDone},
		}
		out, err := in.TransformStreamEvents(context.Background(), events)
		if err != nil {
			t.Fatalf("TransformStreamEvents error: %v", err)
		}
		wire := string(out)
		if !strings.Contains(wire, `"type":"response.completed"`) {
			t.Fatalf("expected normal response.completed, got: %s", wire)
		}
		if strings.Contains(wire, `"type":"response.failed"`) {
			t.Fatalf("unexpected response.failed on normal reply: %s", wire)
		}
	})
}
