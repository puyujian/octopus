package relay

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/bestruirui/octopus/internal/transformer/inbound"
	transformerModel "github.com/bestruirui/octopus/internal/transformer/model"
	"github.com/bestruirui/octopus/internal/transformer/outbound"
)

const overloadedStreamEvent = `{"type":"error","error":{"code":"server_is_overloaded","message":"Our servers are currently overloaded.","type":"service_unavailable_error"}}`
const startedResponsesStream = "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_error\",\"model\":\"gpt-5.6-luna\",\"status\":\"in_progress\",\"output\":[]}}\n\n"
const visibleResponsesStream = startedResponsesStream + "data: {\"type\":\"response.output_text.delta\",\"delta\":\"visible\"}\n\n"

func TestResponsesStreamErrorsAreDeliveredAndMarkedFailed(t *testing.T) {
	for _, failure := range []string{
		overloadedStreamEvent,
		`{"type":"response.failed","response":{"id":"resp_error","status":"failed","error":{"code":"server_is_overloaded","message":"Our servers are currently overloaded."}}}`,
		`{"type":"error","code":"server_is_overloaded","message":"Our servers are currently overloaded."}`,
	} {
		for _, prefix := range []string{"", startedResponsesStream, visibleResponsesStream} {
			ra, recorder := newEmptyStreamTestAttempt(t, inbound.InboundTypeOpenAIResponse, transformerModel.APIFormatOpenAIResponse, outbound.OutboundTypeOpenAIResponse)
			body := prefix + "data: " + failure + "\n\n"
			err := ra.handleStreamResponseV2(context.Background(), sseTestResponse(body))
			if !errors.Is(err, errUpstreamStreamError) || !strings.Contains(err.Error(), "overloaded") {
				t.Fatalf("error disappeared: %v", err)
			}
			output := recorder.Body.String()
			if prefix == visibleResponsesStream {
				if !strings.Contains(output, "response.failed") || !strings.Contains(output, "server_is_overloaded") || strings.Contains(output, "response.completed") {
					t.Fatalf("client did not receive terminal failure: %s", output)
				}
			} else if output != "" {
				t.Fatalf("first error committed the response instead of allowing fallback: %s", output)
			}
		}
	}
}

func TestResponsesPassthroughStreamErrorIsNotCountedAsSuccess(t *testing.T) {
	ra, recorder := newEmptyStreamTestAttempt(t, inbound.InboundTypeOpenAIResponse, transformerModel.APIFormatOpenAIResponse, outbound.OutboundTypeOpenAIResponse)
	cfg := ra.outAdapter.(transformerModel.PassthroughCapable).PassthroughConfig()
	body := visibleResponsesStream + "data: " + overloadedStreamEvent + "\n\n"
	err := ra.handleStreamResponsePassthroughV2(context.Background(), sseTestResponse(body), cfg)
	if !errors.Is(err, errUpstreamStreamError) || !strings.Contains(recorder.Body.String(), "overloaded") {
		t.Fatalf("passthrough swallowed failure: err=%v output=%s", err, recorder.Body.String())
	}
}

func TestResponsesPassthroughCanFailOverAfterSplitStartupEvents(t *testing.T) {
	ra, recorder := newEmptyStreamTestAttempt(t, inbound.InboundTypeOpenAIResponse, transformerModel.APIFormatOpenAIResponse, outbound.OutboundTypeOpenAIResponse)
	cfg := ra.outAdapter.(transformerModel.PassthroughCapable).PassthroughConfig()
	response := sseTestResponse("")
	prelude := strings.ReplaceAll(startedResponsesStream, "\n", "\r\n")
	response.Body = io.NopCloser(io.MultiReader(
		strings.NewReader(prelude[:len(prelude)-1]),
		strings.NewReader("\nevent: error\r\ndata: "+overloadedStreamEvent[:24]),
		strings.NewReader(overloadedStreamEvent[24:]+"\r\n\r\n"),
	))
	err := ra.handleStreamResponsePassthroughV2(context.Background(), response, cfg)
	if !errors.Is(err, errUpstreamStreamError) || ra.streamPayloadWritten.Load() || recorder.Body.Len() != 0 {
		t.Fatalf("startup events prevented failover: err=%v output=%s", err, recorder.Body.String())
	}
}

func TestStreamStartupDoesNotDelayToolCalls(t *testing.T) {
	for _, tc := range []struct {
		format transformerModel.APIFormat
		start  string
		tool   string
	}{
		{
			transformerModel.APIFormatOpenAIChatCompletion,
			`{"choices":[{"delta":{"role":"assistant","content":""}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1"}]}}]}`,
		},
		{
			transformerModel.APIFormatOpenAIResponse,
			`{"type":"response.output_item.added","item":{"type":"message","content":[]}}`,
			`{"type":"response.output_item.added","item":{"type":"function_call","arguments":""}}`,
		},
		{
			transformerModel.APIFormatAnthropicMessage,
			`{"type":"content_block_start","content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_start","content_block":{"type":"tool_use","input":{}}}`,
		},
	} {
		t.Run(string(tc.format), func(t *testing.T) {
			inspect := inspectSSEStart(tc.format)
			prelude := "data: " + tc.start + "\n\n"
			if ready, err := inspect([]byte(prelude), false); ready || err != nil {
				t.Fatalf("startup was not deferred: ready=%t err=%v", ready, err)
			}
			if ready, err := inspect([]byte(prelude+"data: "+tc.tool+"\n\n"), false); !ready || err != nil {
				t.Fatalf("tool event was not committed: ready=%t err=%v", ready, err)
			}
		})
	}
}
