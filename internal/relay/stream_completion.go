package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/bestruirui/octopus/internal/relay/stream"
	"github.com/bestruirui/octopus/internal/transformer/model"
)

// upstreamStreamCompletion watches provider events before conversion. Inbound
// adapters may emit their own finish events, which cannot prove upstream
// completion. Only small protocol metadata is retained, never response text.
const maxStreamRefusalSnippetBytes = 96

type upstreamStreamCompletion struct {
	format          model.APIFormat
	terminal        bool
	done            bool
	contentFiltered bool
	hasToolCalls    bool
	textOverflow    bool
	textSnippet     strings.Builder
	choices         map[int]bool
}

func (s *upstreamStreamCompletion) recordTextSnippet(chunk string) {
	if s.textOverflow || chunk == "" {
		return
	}
	if s.textSnippet.Len()+len(chunk) > maxStreamRefusalSnippetBytes {
		s.textOverflow = true
		s.textSnippet.Reset()
		return
	}
	s.textSnippet.WriteString(chunk)
}

func (s *upstreamStreamCompletion) isContentFiltered() bool {
	if s.contentFiltered {
		return true
	}
	if !s.hasToolCalls && !s.textOverflow && isExactUpstreamRefusalText(s.textSnippet.String()) {
		return true
	}
	return false
}

func (s *upstreamStreamCompletion) observe(data []byte) error {
	data = bytes.TrimSpace(data)
	if bytes.Equal(data, []byte("[DONE]")) {
		// A transport marker cannot replace a missing semantic finish event.
		if !s.complete() {
			return stream.ErrIncompleteUpstreamStream
		}
		s.done = true
		return nil
	}
	var event struct {
		Type     string `json:"type"`
		Response *struct {
			Error *struct {
				Code    json.RawMessage `json:"code"`
				Message string          `json:"message"`
			} `json:"error"`
		} `json:"response"`
		Choices []struct {
			Index        int     `json:"index"`
			FinishReason *string `json:"finish_reason"`
			Delta        *struct {
				Content   string            `json:"content"`
				ToolCalls []json.RawMessage `json:"tool_calls"`
			} `json:"delta"`
		} `json:"choices"`
		Candidates []struct {
			Index        int    `json:"index"`
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		PromptFeedback *struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
	}
	if json.Unmarshal(data, &event) != nil {
		return nil // The outbound adapter handles malformed provider payloads.
	}
	switch {
	case strings.HasPrefix(event.Type, "response."):
		s.format = model.APIFormatOpenAIResponse
		switch event.Type {
		case "response.completed", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
			s.terminal = true
			if event.Type == "response.failed" && event.Response != nil && event.Response.Error != nil {
				code := strings.Trim(strings.TrimSpace(string(event.Response.Error.Code)), `"`)
				if model.ParseFinishReason(code) == model.FinishReasonContentFilter || strings.Contains(strings.ToLower(event.Response.Error.Message), "content_filter") {
					s.contentFiltered = true
				}
			}
		}
	case event.Type == "message_start" || event.Type == "message_delta" || event.Type == "message_stop":
		s.format = model.APIFormatAnthropicMessage
		if event.Type == "message_stop" {
			s.terminal = true
		}
	case len(event.Choices) > 0:
		s.format = model.APIFormatOpenAIChatCompletion
		for _, choice := range event.Choices {
			if choice.Delta != nil {
				if len(choice.Delta.ToolCalls) > 0 {
					s.hasToolCalls = true
				}
				if choice.Delta.Content != "" {
					s.recordTextSnippet(choice.Delta.Content)
				}
			}
			finished := choice.FinishReason != nil && *choice.FinishReason != ""
			s.observeChoice(choice.Index, finished)
			if finished && model.FinishReasonFromOpenAI(*choice.FinishReason) == model.FinishReasonContentFilter {
				s.contentFiltered = true
			}
		}
	case len(event.Candidates) > 0:
		s.format = model.APIFormatGeminiContents
		for _, candidate := range event.Candidates {
			s.observeChoice(candidate.Index, candidate.FinishReason != "")
		}
	case event.PromptFeedback != nil && event.PromptFeedback.BlockReason != "":
		s.format = model.APIFormatGeminiContents
		s.terminal = true
	}
	return nil
}

func (s *upstreamStreamCompletion) observeChoice(index int, finished bool) {
	if s.choices == nil {
		s.choices = make(map[int]bool)
	}
	s.choices[index] = s.choices[index] || finished
}

func (s *upstreamStreamCompletion) complete() bool {
	if s.terminal {
		return true
	}
	if s.format != model.APIFormatOpenAIChatCompletion && s.format != model.APIFormatGeminiContents {
		return false
	}
	if len(s.choices) == 0 {
		return false
	}
	for _, finished := range s.choices {
		if !finished {
			return false
		}
	}
	return true
}

// Flush a converted terminal event when a provider ends at its semantic finish
// without a separate transport marker (or without optional usage). This is only
// allowed after completion has been verified against the provider's own events.
func (ra *relayAttempt) finishConvertedStream(ctx context.Context, completion *upstreamStreamCompletion) error {
	if !completion.complete() {
		return stream.ErrIncompleteUpstreamStream
	}
	contentFiltered := completion.isContentFiltered()
	if ra.relayKit != nil && ra.relayKit.stream != nil {
		if err := ra.finishRelayKitStream(ctx, contentFiltered); err != nil {
			return err
		}
		if contentFiltered {
			return contentFilterError(model.FinishReasonContentFilter)
		}
		return nil
	}
	if !completion.done && ctx.Err() == nil {
		data, err := ra.inAdapter.TransformStream(ctx, &model.InternalLLMResponse{Object: "[DONE]"})
		if err != nil {
			return err
		}
		if len(data) > 0 {
			writer := ra.getStreamWriter()
			if _, err := writer.Write(data); err != nil {
				return err
			}
			writer.Flush()
		}
	}
	if contentFiltered {
		return contentFilterError(model.FinishReasonContentFilter)
	}
	return nil
}

func (ra *relayAttempt) writeOpenAIStreamFailure(ctx context.Context, writer stream.StreamWriter) {
	switch ra.internalRequest.RawAPIFormat {
	case model.APIFormatOpenAIChatCompletion, model.APIFormatOpenAIResponse:
	default:
		return
	}
	const message = "Upstream stream disconnected before completion"
	if ra.relayKit != nil && ra.relayKit.stream != nil {
		data := ra.relayKit.failStream("upstream_stream_error", message)
		if len(data) > 0 {
			if _, err := writer.Write(data); err == nil {
				writer.Flush()
			}
			return
		}
	}
	data, err := ra.inAdapter.TransformStream(ctx, &model.InternalLLMResponse{
		Error: &model.ResponseError{Detail: model.ErrorDetail{
			Type:    "upstream_stream_error",
			Code:    "upstream_stream_error",
			Message: message,
		}},
	})
	if err != nil || len(data) == 0 {
		return
	}
	if _, err := writer.Write(data); err == nil {
		writer.Flush()
	}
}
