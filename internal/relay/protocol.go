package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/bestruirui/octopus/internal/transformer/model"
	"github.com/tidwall/gjson"
	"github.com/tmaxmax/go-sse"
)

var errUpstreamStreamError = errors.New("upstream stream error event")
var errUpstreamContentFilter = errors.New("upstream content filter")

func isContentFilterError(err error) bool {
	return errors.Is(err, errUpstreamContentFilter)
}

func contentFilterError(reason model.FinishReason) error {
	if reason == "" {
		reason = model.FinishReasonContentFilter
	}
	return fmt.Errorf("%w: %w: finish_reason=%s", errUpstreamStreamError, errUpstreamContentFilter, reason)
}

func isExactUpstreamRefusalText(text string) bool {
	return strings.EqualFold(strings.TrimSpace(text), "Sorry, I can't respond to this question.")
}

func inspectInternalContentFilter(resp *model.InternalLLMResponse) error {
	if resp == nil {
		return nil
	}
	for _, choice := range resp.Choices {
		if choice.FinishReason != nil && model.FinishReasonFromOpenAI(*choice.FinishReason) == model.FinishReasonContentFilter {
			return contentFilterError(model.FinishReasonContentFilter)
		}
		if choice.Message != nil && len(choice.Message.ToolCalls) == 0 && choice.Message.Content.Content != nil {
			if isExactUpstreamRefusalText(*choice.Message.Content.Content) {
				return contentFilterError(model.FinishReasonContentFilter)
			}
		}
	}
	return nil
}

func inspectRawNonStreamContentFilter(format model.APIFormat, body []byte) error {
	if len(body) == 0 {
		return nil
	}
	switch format {
	case model.APIFormatOpenAIChatCompletion:
		return inspectOpenAIChatEvent(body)
	case model.APIFormatOpenAIResponse:
		var probe struct {
			Status string `json:"status"`
			Error  *struct {
				Code    json.RawMessage `json:"code"`
				Message string          `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(body, &probe) != nil {
			return nil
		}
		if probe.Status == "failed" && probe.Error != nil {
			code := strings.Trim(strings.TrimSpace(string(probe.Error.Code)), `"`)
			if model.ParseFinishReason(code) == model.FinishReasonContentFilter || strings.Contains(strings.ToLower(probe.Error.Message), "content_filter") {
				return contentFilterError(model.FinishReasonContentFilter)
			}
		}
	}
	return nil
}

// inspectSSEStart scans the growing buffer one line at a time. A passthrough
// read may contain several events or end halfway through a line.
func inspectSSEStart(format model.APIFormat) func([]byte, bool) (bool, error) {
	var cursor, lineStart, eventStart int
	return func(output []byte, atEOF bool) (bool, error) {
		for cursor < len(output) {
			lineEnd := bytes.IndexAny(output[cursor:], "\r\n")
			if lineEnd < 0 {
				cursor = len(output)
				break
			}
			lineEnd += cursor
			cursor = lineEnd + 1
			if output[lineEnd] == '\r' {
				if cursor == len(output) && !atEOF {
					cursor = lineEnd
					break
				}
				if cursor < len(output) && output[cursor] == '\n' {
					cursor++
				}
			}
			blank := lineStart == lineEnd
			lineStart = cursor
			if !blank {
				continue
			}
			ready, err := inspectSSEStartEvent(format, output[eventStart:cursor])
			eventStart = cursor
			if ready || err != nil {
				return ready, err
			}
		}
		if atEOF && eventStart < len(output) {
			return inspectSSEStartEvent(format, output[eventStart:])
		}
		return false, nil
	}
}

func inspectSSEStartEvent(format model.APIFormat, frame []byte) (bool, error) {
	for event, err := range sse.Read(bytes.NewReader(frame), &sse.ReadConfig{MaxEventSize: maxSSEEventSize}) {
		if err != nil {
			return false, err
		}
		if strings.TrimSpace(event.Data) == "" {
			continue
		}
		if err := inspectSSEEventError(format, event.Type, []byte(event.Data)); err != nil {
			return false, err
		}
		if !isStreamStartupEvent(format, gjson.Parse(event.Data)) {
			return true, nil
		}
	}
	return false, nil
}

func isStreamStartupEvent(format model.APIFormat, event gjson.Result) bool {
	switch format {
	case model.APIFormatOpenAIChatCompletion:
		choices := event.Get("choices")
		if !choices.IsArray() || !emptyStreamField(event.Get("citations")) {
			return false
		}
		for _, choice := range choices.Array() {
			if !emptyStreamField(choice.Get("finish_reason")) || !emptyStreamField(choice.Get("message")) ||
				!emptyStreamField(choice.Get("logprobs.content")) || !emptyStreamField(choice.Get("logprobs.refusal")) {
				return false
			}
			var hasDelta bool
			choice.Get("delta").ForEach(func(key, value gjson.Result) bool {
				hasDelta = key.Str != "role" && !emptyStreamField(value)
				return !hasDelta
			})
			if hasDelta {
				return false
			}
		}
		return true

	case model.APIFormatOpenAIResponse:
		switch event.Get("type").Str {
		case "response.created", "response.in_progress", "response.queued":
			return emptyStreamField(event.Get("response.output"))
		case "response.output_item.added":
			item := event.Get("item")
			kind := item.Get("type").Str
			return (kind == "message" || kind == "reasoning") &&
				emptyStreamField(item.Get("content")) && emptyStreamField(item.Get("summary")) &&
				emptyStreamField(item.Get("reasoning_content")) && emptyStreamField(item.Get("encrypted_content"))
		case "response.content_part.added":
			part := event.Get("part")
			switch part.Get("type").Str {
			case "output_text", "reasoning_text", "refusal":
				return emptyStreamField(part.Get("text")) && emptyStreamField(part.Get("refusal")) && emptyStreamField(part.Get("annotations"))
			}
		case "response.reasoning_summary_part.added":
			return emptyStreamField(event.Get("part.text"))
		case "response.output_text.delta", "response.reasoning_text.delta", "response.reasoning_summary_text.delta", "response.refusal.delta":
			return emptyStreamField(event.Get("delta"))
		}

	case model.APIFormatAnthropicMessage:
		switch event.Get("type").Str {
		case "message_start":
			return emptyStreamField(event.Get("message.content"))
		case "ping", "content_block_stop":
			return true
		case "content_block_start":
			block := event.Get("content_block")
			switch block.Get("type").Str {
			case "text", "thinking":
				return emptyStreamField(block.Get("text")) && emptyStreamField(block.Get("thinking")) &&
					emptyStreamField(block.Get("signature")) && emptyStreamField(block.Get("citations"))
			}
		case "content_block_delta":
			delta := event.Get("delta")
			switch delta.Get("type").Str {
			case "text_delta":
				return emptyStreamField(delta.Get("text"))
			case "thinking_delta":
				return emptyStreamField(delta.Get("thinking"))
			case "signature_delta":
				return emptyStreamField(delta.Get("signature"))
			case "input_json_delta":
				return emptyStreamField(delta.Get("partial_json"))
			}
		case "message_delta":
			return emptyStreamField(event.Get("delta.stop_reason"))
		}
	}
	return false
}

func emptyStreamField(value gjson.Result) bool {
	return value.Type == gjson.Null || (value.Type == gjson.String && value.Str == "") ||
		(value.IsArray() && len(value.Array()) == 0)
}

func inspectSSEEventError(inboundFormat model.APIFormat, eventType string, data []byte) error {
	if string(data) == "[DONE]" {
		return nil
	}

	switch inboundFormat {
	case model.APIFormatOpenAIChatCompletion:
		return inspectOpenAIChatEvent(data)
	case model.APIFormatOpenAIResponse:
		return inspectOpenAIResponseEvent(eventType, data)
	case model.APIFormatAnthropicMessage:
		return inspectAnthropicEvent(eventType, data)
	default:
		return nil
	}
}

// extractSSEData extracts the JSON payload from an SSE "data:" line.
func extractSSEData(output []byte) []byte {
	s := string(output)
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "data:") {
			return []byte(strings.TrimSpace(line[5:]))
		}
	}
	return nil
}

func inspectOpenAIChatEvent(data []byte) error {
	var probe struct {
		Error   *json.RawMessage `json:"error,omitempty"`
		Choices []struct {
			FinishReason *string `json:"finish_reason,omitempty"`
		} `json:"choices,omitempty"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil
	}
	if probe.Error != nil && string(*probe.Error) != "null" {
		var detail struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		}
		_ = json.Unmarshal(*probe.Error, &detail)
		msg := detail.Message
		if msg == "" {
			msg = "upstream stream error"
		}
		return fmt.Errorf("%w: %s", errUpstreamStreamError, msg)
	}
	for _, choice := range probe.Choices {
		if choice.FinishReason != nil && model.FinishReasonFromOpenAI(*choice.FinishReason) == model.FinishReasonContentFilter {
			return contentFilterError(model.FinishReasonContentFilter)
		}
	}
	return nil
}

func inspectOpenAIResponseEvent(eventType string, data []byte) error {
	var probe struct {
		Type     string `json:"type"`
		Response *struct {
			Status string `json:"status"`
			Error  *struct {
				Code    json.RawMessage `json:"code"`
				Message string          `json:"message"`
				Type    string          `json:"type"`
			} `json:"error"`
		} `json:"response"`
		Message string          `json:"message"`
		Code    json.RawMessage `json:"code"`
		Error   *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil
	}

	if probe.Type != "" {
		eventType = probe.Type
	}
	switch eventType {
	case "response.failed":
		if probe.Response != nil && probe.Response.Error != nil {
			code := strings.Trim(strings.TrimSpace(string(probe.Response.Error.Code)), `"`)
			msg := probe.Response.Error.Message
			if model.ParseFinishReason(code) == model.FinishReasonContentFilter || strings.Contains(strings.ToLower(msg), "content_filter") {
				if msg == "" {
					msg = "finish_reason=content_filter"
				}
				return fmt.Errorf("%w: %w: %s", errUpstreamStreamError, errUpstreamContentFilter, msg)
			}
			return fmt.Errorf("%w: %s", errUpstreamStreamError, msg)
		}
		return fmt.Errorf("%w: response failed", errUpstreamStreamError)
	case "response.incomplete":
		return fmt.Errorf("%w: response incomplete", errUpstreamStreamError)
	case "response.cancelled", "response.canceled":
		return fmt.Errorf("%w: response cancelled", errUpstreamStreamError)
	case "error":
		msg := probe.Message
		if probe.Error != nil && probe.Error.Message != "" {
			msg = probe.Error.Message
		}
		if msg == "" {
			msg = "responses stream error"
		}
		return fmt.Errorf("%w: %s", errUpstreamStreamError, msg)
	}

	return nil
}

func inspectAnthropicEvent(eventType string, data []byte) error {
	var probe struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil
	}

	if eventType == "error" || probe.Type == "error" {
		var failure struct {
			Error struct {
				Message string `json:"message"`
				Type    string `json:"type"`
			} `json:"error"`
		}
		_ = json.Unmarshal(data, &failure)
		msg := failure.Error.Message
		if msg == "" {
			msg = "anthropic stream error"
		}
		return fmt.Errorf("%w: %s", errUpstreamStreamError, msg)
	}

	return nil
}
