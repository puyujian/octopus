package relay

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/bestruirui/octopus/internal/transformer/inbound"
	transformerModel "github.com/bestruirui/octopus/internal/transformer/model"
	"github.com/bestruirui/octopus/internal/transformer/outbound"
)

func TestConvertedChatStreamContentFilterBeforePayloadAllowsFailover(t *testing.T) {
	ra, recorder := newEmptyStreamTestAttempt(t, inbound.InboundTypeOpenAIResponse, transformerModel.APIFormatOpenAIResponse, outbound.OutboundTypeOpenAIChat)

	body := strings.Join([]string{
		`data: {"id":"chatcmpl-cf1","model":"deepseek-v4.1-flash","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl-cf1","model":"deepseek-v4.1-flash","choices":[{"index":0,"delta":{"content":"\nSorry, I can't respond to this question.\n"},"finish_reason":"content_filter"}]}`,
		"",
		`data: [DONE]`,
		"",
	}, "\n")

	err := ra.handleStreamResponseV2(context.Background(), sseTestResponse(body))
	if !isContentFilterError(err) {
		t.Fatalf("expected content_filter error, got %v", err)
	}
	if ra.streamPayloadWritten.Load() || recorder.Body.Len() != 0 {
		t.Fatalf("expected zero bytes committed before failover, written=%t body=%q", ra.streamPayloadWritten.Load(), recorder.Body.String())
	}
}

func TestConvertedChatStreamContentFilterMidStreamEmitsFailedErrorAndMarksFailed(t *testing.T) {
	cases := []struct {
		name string
		tail string
	}{
		{
			name: "done_without_usage",
			tail: "data: [DONE]\n\n",
		},
		{
			name: "usage_then_done",
			tail: `data: {"id":"chatcmpl-cf2","model":"deepseek-v4.1-flash","choices":[],"usage":{"prompt_tokens":69,"completion_tokens":138,"total_tokens":207}}` + "\n\ndata: [DONE]\n\n",
		},
		{
			name: "eof_without_done",
			tail: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ra, recorder := newEmptyStreamTestAttempt(t, inbound.InboundTypeOpenAIResponse, transformerModel.APIFormatOpenAIResponse, outbound.OutboundTypeOpenAIChat)

			body := strings.Join([]string{
				`data: {"id":"chatcmpl-cf2","model":"deepseek-v4.1-flash","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"checking local proxy"},"finish_reason":null}]}`,
				"",
				`data: {"id":"chatcmpl-cf2","model":"deepseek-v4.1-flash","choices":[{"index":0,"delta":{"content":"\nSorry, I can't respond to this question.\n"},"finish_reason":"content_filter"}]}`,
				"",
			}, "\n") + "\n" + tc.tail

			err := ra.handleStreamResponseV2(context.Background(), sseTestResponse(body))
			if !isContentFilterError(err) || !errors.Is(err, errUpstreamStreamError) {
				t.Fatalf("expected content_filter + stream error, got %v", err)
			}
			if !ra.streamPayloadWritten.Load() {
				t.Fatal("expected streamPayloadWritten=true after reasoning delta was forwarded")
			}
			wire := recorder.Body.String()
			if strings.Count(wire, `"type":"response.failed"`) != 1 {
				t.Fatalf("expected exactly one response.failed terminal event, got: %s", wire)
			}
			if !strings.Contains(wire, `"code":"content_filter"`) {
				t.Fatalf("expected explicit content_filter error code in response.failed, got: %s", wire)
			}
			if strings.Contains(wire, `"type":"response.completed"`) {
				t.Fatalf("must not emit response.completed after content_filter: %s", wire)
			}
		})
	}
}

func TestNonStreamContentFilterPreventsWriteAndAllowsFailover(t *testing.T) {
	cfJSON := `{"id":"chatcmpl-cf3","object":"chat.completion","model":"deepseek-v4.1-flash","choices":[{"index":0,"message":{"role":"assistant","content":"Sorry, I can't respond to this question."},"finish_reason":"content_filter"}]}`

	t.Run("standard_converted", func(t *testing.T) {
		ra, recorder := newEmptyStreamTestAttempt(t, inbound.InboundTypeOpenAIResponse, transformerModel.APIFormatOpenAIResponse, outbound.OutboundTypeOpenAIChat)
		ra.internalRequest.Stream = boolPtr(false)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader([]byte(cfJSON))),
		}
		err := ra.handleResponse(context.Background(), resp)
		if !isContentFilterError(err) {
			t.Fatalf("expected content_filter error, got %v", err)
		}
		if recorder.Body.Len() != 0 {
			t.Fatalf("non-stream content_filter must not commit body to client, got: %s", recorder.Body.String())
		}
	})

	t.Run("passthrough", func(t *testing.T) {
		ra, recorder := newEmptyStreamTestAttempt(t, inbound.InboundTypeOpenAIChat, transformerModel.APIFormatOpenAIChatCompletion, outbound.OutboundTypeOpenAIChat)
		ra.internalRequest.Stream = boolPtr(false)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader([]byte(cfJSON))),
		}
		err := ra.handleResponsePassthrough(context.Background(), resp, transformerModel.PassthroughConfig{})
		if !isContentFilterError(err) {
			t.Fatalf("expected content_filter error, got %v", err)
		}
		if recorder.Body.Len() != 0 {
			t.Fatalf("non-stream passthrough content_filter must not commit body to client, got: %s", recorder.Body.String())
		}
	})
}

func TestChatPassthroughStreamContentFilterFails(t *testing.T) {
	t.Run("before_payload_allows_failover", func(t *testing.T) {
		ra, recorder := newEmptyStreamTestAttempt(t, inbound.InboundTypeOpenAIChat, transformerModel.APIFormatOpenAIChatCompletion, outbound.OutboundTypeOpenAIChat)
		body := strings.Join([]string{
			`data: {"id":"c1","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
			"",
			`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"Sorry"},"finish_reason":"content_filter"}]}`,
			"",
			`data: [DONE]`,
			"",
		}, "\n")
		err := ra.handleStreamResponsePassthroughV2(context.Background(), sseTestResponse(body), transformerModel.PassthroughConfig{})
		if !isContentFilterError(err) {
			t.Fatalf("expected content_filter error, got %v", err)
		}
		if ra.streamPayloadWritten.Load() || recorder.Body.Len() != 0 {
			t.Fatalf("expected zero bytes committed before failover, got %q", recorder.Body.String())
		}
	})

	t.Run("mid_stream_marks_failed", func(t *testing.T) {
		ra, recorder := newEmptyStreamTestAttempt(t, inbound.InboundTypeOpenAIChat, transformerModel.APIFormatOpenAIChatCompletion, outbound.OutboundTypeOpenAIChat)
		body := strings.Join([]string{
			`data: {"id":"c2","choices":[{"index":0,"delta":{"role":"assistant","content":"hello"},"finish_reason":null}]}`,
			"",
			`data: {"id":"c2","choices":[{"index":0,"delta":{"content":"Sorry"},"finish_reason":"content_filter"}]}`,
			"",
			`data: [DONE]`,
			"",
		}, "\n")
		err := ra.handleStreamResponsePassthroughV2(context.Background(), sseTestResponse(body), transformerModel.PassthroughConfig{})
		if !isContentFilterError(err) {
			t.Fatalf("expected content_filter error, got %v", err)
		}
		if !ra.streamPayloadWritten.Load() || !strings.Contains(recorder.Body.String(), "hello") {
			t.Fatalf("expected partial stream recorded, got %q", recorder.Body.String())
		}
	})
}

func TestResetInboundAdapterAllowsCleanFailover(t *testing.T) {
	ra, recorder := newEmptyStreamTestAttempt(t, inbound.InboundTypeOpenAIResponse, transformerModel.APIFormatOpenAIResponse, outbound.OutboundTypeOpenAIChat)

	badBody := strings.Join([]string{
		`data: {"id":"c-bad","model":"deepseek-v4.1-flash","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
		"",
		`data: {"id":"c-bad","model":"deepseek-v4.1-flash","choices":[{"index":0,"delta":{"content":"Sorry"},"finish_reason":"content_filter"}]}`,
		"",
	}, "\n")
	if err := ra.handleStreamResponseV2(context.Background(), sseTestResponse(badBody)); !isContentFilterError(err) {
		t.Fatalf("attempt 1 expected content_filter, got %v", err)
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("attempt 1 committed bytes: %s", recorder.Body.String())
	}

	ra.inAdapter = resetInboundAdapter(inbound.InboundTypeOpenAIResponse, ra.inAdapter)
	ra.outAdapter = outbound.Get(outbound.OutboundTypeOpenAIChat)
	goodBody := strings.Join([]string{
		`data: {"id":"c-ok","model":"DeepSeek-Flash","choices":[{"index":0,"delta":{"role":"assistant","content":"all good"},"finish_reason":null}]}`,
		"",
		`data: {"id":"c-ok","model":"DeepSeek-Flash","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		"",
		`data: [DONE]`,
		"",
	}, "\n")
	if err := ra.handleStreamResponseV2(context.Background(), sseTestResponse(goodBody)); err != nil {
		t.Fatalf("attempt 2 expected success, got %v", err)
	}
	wire := recorder.Body.String()
	if !strings.Contains(wire, `"type":"response.created"`) || !strings.Contains(wire, `"type":"response.completed"`) || !strings.Contains(wire, "all good") {
		t.Fatalf("attempt 2 missing clean Responses lifecycle: %s", wire)
	}
	if strings.Contains(wire, `"type":"response.failed"`) {
		t.Fatalf("attempt 2 leaked failure from attempt 1: %s", wire)
	}
}

func TestSilentUpstreamRefusalSentenceTriggersContentFilter(t *testing.T) {
	t.Run("stop_with_exact_refusal_sentence_marks_failed_and_emits_retry_hint", func(t *testing.T) {
		ra, recorder := newEmptyStreamTestAttempt(t, inbound.InboundTypeOpenAIResponse, transformerModel.APIFormatOpenAIResponse, outbound.OutboundTypeOpenAIChat)
		body := strings.Join([]string{
			`data: {"id":"c-refuse","model":"deepseek-v4.1-flash","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"checking proxy..."},"finish_reason":null}]}`,
			"",
			`data: {"id":"c-refuse","model":"deepseek-v4.1-flash","choices":[{"index":0,"delta":{"content":"\nSorry, I can't respond to this question.\n"},"finish_reason":null}]}`,
			"",
			`data: {"id":"c-refuse","model":"deepseek-v4.1-flash","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			"",
			`data: [DONE]`,
			"",
		}, "\n")
		err := ra.handleStreamResponseV2(context.Background(), sseTestResponse(body))
		if !isContentFilterError(err) {
			t.Fatalf("expected content_filter error for exact refusal sentence, got %v", err)
		}
		wire := recorder.Body.String()
		if !strings.Contains(wire, `"type":"response.failed"`) || !strings.Contains(wire, "please retry your request") {
			t.Fatalf("expected response.failed with retry hint, got: %s", wire)
		}
	})

	t.Run("stop_with_normal_sentence_containing_phrase_succeeds", func(t *testing.T) {
		ra, recorder := newEmptyStreamTestAttempt(t, inbound.InboundTypeOpenAIResponse, transformerModel.APIFormatOpenAIResponse, outbound.OutboundTypeOpenAIChat)
		body := strings.Join([]string{
			`data: {"id":"c-ok-phrase","model":"deepseek-v4.1-flash","choices":[{"index":0,"delta":{"role":"assistant","content":"The message Sorry, I can't respond to this question. comes from upstream."},"finish_reason":null}]}`,
			"",
			`data: {"id":"c-ok-phrase","model":"deepseek-v4.1-flash","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			"",
			`data: [DONE]`,
			"",
		}, "\n")
		if err := ra.handleStreamResponseV2(context.Background(), sseTestResponse(body)); err != nil {
			t.Fatalf("expected nil error for normal text mentioning refusal phrase, got %v", err)
		}
		if !strings.Contains(recorder.Body.String(), `"type":"response.completed"`) {
			t.Fatalf("expected response.completed, got: %s", recorder.Body.String())
		}
	})
}
