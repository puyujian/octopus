package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	relayTypes "github.com/QuantumNous/new-api/relaykit/types"
	openaiInbound "github.com/bestruirui/octopus/internal/transformer/inbound/openai"
	"github.com/bestruirui/octopus/internal/transformer/model"
	"github.com/bestruirui/octopus/internal/transformer/outbound"
	"github.com/bestruirui/octopus/internal/utils/log"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type relayKitConversion struct {
	client, upstream relayTypes.RelayFormat
	meta             *convmeta.Values
	stream           *relayconvert.ResponseStreamState
	aggregator       model.StreamAggregator
	usage            *model.Usage
	responseID       string
	responseOutput   json.RawMessage
	sequenceNumber   int
	contentParts     map[[2]int]bool
}

func relayKitClientFormat(format model.APIFormat) relayTypes.RelayFormat {
	switch format {
	case model.APIFormatOpenAIChatCompletion:
		return relayTypes.RelayFormatOpenAI
	case model.APIFormatOpenAIResponse:
		return relayTypes.RelayFormatOpenAIResponses
	case model.APIFormatAnthropicMessage:
		return relayTypes.RelayFormatClaude
	default:
		return ""
	}
}

func relayKitUpstreamFormat(typ outbound.OutboundType) relayTypes.RelayFormat {
	switch typ {
	case outbound.OutboundTypeOpenAIChat:
		return relayTypes.RelayFormatOpenAI
	case outbound.OutboundTypeOpenAIResponse:
		return relayTypes.RelayFormatOpenAIResponses
	case outbound.OutboundTypeAnthropic:
		return relayTypes.RelayFormatClaude
	case outbound.OutboundTypeGemini:
		return relayTypes.RelayFormatGemini
	default:
		return ""
	}
}

// The provider adapter owns HTTP and channel-specific request options. RelayKit
// converts the conversation and its tools between the two wire protocols.
func (ra *relayAttempt) prepareRelayKit(ctx context.Context, req *model.InternalLLMRequest, wire *http.Request) *relayKitConversion {
	client := relayKitClientFormat(req.RawAPIFormat)
	upstream := relayKitUpstreamFormat(ra.channel.Type)
	if client == "" || upstream == "" || client == upstream || !ra.relayKitRequestSupported(req) {
		return nil
	}

	meta := &convmeta.Values{
		OriginModelName:     ra.requestModel,
		UpstreamModelName:   req.Model,
		ChannelMetaAttached: true,
		IsStream:            req.Stream != nil && *req.Stream,
		Options: &convmeta.Options{
			Claude:         convmeta.ClaudeOptions{DefaultMaxTokens: func(string) int { return 8192 }},
			ToolLossPolicy: relayTypes.ConversionLossPolicyStrict,
		},
	}
	fields := []string{"tools", "tool_choice"}
	var source any
	switch client {
	case relayTypes.RelayFormatOpenAI:
		source = &dto.GeneralOpenAIRequest{}
	case relayTypes.RelayFormatOpenAIResponses:
		source = &dto.OpenAIResponsesRequest{}
	case relayTypes.RelayFormatClaude:
		source = &dto.ClaudeRequest{}
	}
	if err := json.Unmarshal(ra.rawBody, source); err != nil {
		log.Debugf("relaykit request decode %s: %v", client, err)
		return nil
	}
	switch source := source.(type) {
	case *dto.GeneralOpenAIRequest:
		source.Model = req.Model
	case *dto.OpenAIResponsesRequest:
		source.Model = req.Model
	case *dto.ClaudeRequest:
		source.Model = req.Model
	}

	switch upstream {
	case relayTypes.RelayFormatOpenAI:
		fields = append(fields, "messages")
	case relayTypes.RelayFormatOpenAIResponses:
		fields = append(fields, "input", "instructions")
	case relayTypes.RelayFormatClaude:
		fields = append(fields, "messages", "system")
	case relayTypes.RelayFormatGemini:
		fields = []string{"contents", "systemInstruction", "tools", "toolConfig"}
	}

	result, err := relayconvert.ConvertRequest(ctx, meta, upstream, source)
	if err != nil {
		log.Debugf("relaykit request %s to %s: %v", client, upstream, err)
		return nil
	}
	converted, err := json.Marshal(result.Value)
	if err != nil {
		log.Debugf("relaykit request encoding %s: %v", upstream, err)
		return nil
	}
	body, err := readOutboundRequestBody(wire)
	if err != nil {
		return nil
	}
	body, err = model.MergeJSONFields(body, converted, fields...)
	if err != nil {
		log.Debugf("relaykit request body %s: %v", upstream, err)
		return nil
	}

	conversion := &relayKitConversion{client: client, upstream: upstream, meta: meta}
	if meta.IsStream && relayKitStreamSupported(upstream, req.Model, body) {
		conversion.stream, err = relayconvert.NewResponseStreamState(upstream, client, relayconvert.ResponseStreamOptions{
			IncludeUsage:       true,
			EmitSequenceNumber: true,
		})
		if err != nil {
			log.Debugf("relaykit stream %s to %s: %v", upstream, client, err)
			return nil
		}
	}
	wire.ContentLength = int64(len(body))
	wire.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	wire.Body, _ = wire.GetBody()
	log.Debugf("relaykit request conversion %s to %s", client, upstream)
	return conversion
}

func relayKitStreamSupported(upstream relayTypes.RelayFormat, modelName string, body []byte) bool {
	// Gemini thought signatures and Anthropic's signed thinking blocks carry
	// replay metadata that RelayKit's downstream events do not yet preserve.
	modelName = strings.ToLower(modelName)
	if upstream == relayTypes.RelayFormatGemini && (strings.Contains(modelName, "gemini-3") || strings.Contains(modelName, "gemini-4")) {
		return false
	}
	return upstream != relayTypes.RelayFormatClaude || !gjson.GetBytes(body, "thinking").Exists()
}

// Provider-native history, media and hosted tools use Octopus's existing
// representations. They carry data needed for replay, caching and tool policy.
func (ra *relayAttempt) relayKitRequestSupported(req *model.InternalLLMRequest) bool {
	if len(ra.rawBody) == 0 || req.IsOpenAIExactReplayRequest() || requiresUpstreamWSContinuation(req) {
		return false
	}
	if req.RawAPIFormat == model.APIFormatAnthropicMessage &&
		(gjson.GetBytes(ra.rawBody, "tool_addition").Exists() || gjson.GetBytes(ra.rawBody, "tool_removal").Exists()) {
		return false
	}
	for _, tool := range req.Tools {
		if tool.Type != "function" {
			return false
		}
	}
	for _, message := range req.Messages {
		if message.CacheControl != nil || message.ReasoningSignature != nil ||
			len(message.ReasoningBlocks) > 0 || len(message.ReasoningItems) > 0 ||
			len(message.InlineToolResults) > 0 || len(message.Images) > 0 || message.Audio != nil {
			return false
		}
		for _, part := range message.Content.MultipleContent {
			if part.Type != "text" || part.CacheControl != nil {
				return false
			}
		}
	}
	return true
}

func (c *relayKitConversion) decodeResponse(body []byte, stream bool) (any, error) {
	var response any
	switch c.upstream {
	case relayTypes.RelayFormatOpenAI:
		response = &dto.OpenAITextResponse{}
		if stream {
			response = &dto.ChatCompletionsStreamResponse{}
		}
	case relayTypes.RelayFormatOpenAIResponses:
		response = &dto.OpenAIResponsesResponse{}
		if stream {
			response = &dto.ResponsesStreamResponse{}
		}
	case relayTypes.RelayFormatClaude:
		response = &dto.ClaudeResponse{}
	case relayTypes.RelayFormatGemini:
		response = &dto.GeminiChatResponse{}
	}
	return response, json.Unmarshal(body, response)
}

func (ra *relayAttempt) handleRelayKitResponse(ctx context.Context, response *http.Response) error {
	if response == nil || response.Body == nil {
		return errors.New("response body is nil")
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return fmt.Errorf("read upstream response: %w", err)
	}
	// The upstream usage and model are also used by billing and relay logs.
	snapshot := *response
	snapshot.Body = io.NopCloser(bytes.NewReader(body))
	internal, err := ra.decodeUpstreamResponse(ctx, &snapshot)
	if err != nil {
		return err
	}
	if err := inspectInternalContentFilter(internal); err != nil {
		return err
	}
	wire, err := ra.inAdapter.TransformResponse(ctx, internal)
	if err != nil {
		return fmt.Errorf("failed to transform inbound response: %w", err)
	}
	conversion := ra.relayKit
	if converted, err := conversion.convertResponse(ctx, body, wire, internal); err == nil {
		wire = converted
	} else {
		log.Debugf("relaykit response %s to %s: %v", conversion.upstream, conversion.client, err)
	}
	ra.c.Data(http.StatusOK, "application/json", wire)
	return nil
}

func (c *relayKitConversion) convertResponse(ctx context.Context, source, wire []byte, internal *model.InternalLLMResponse) ([]byte, error) {
	if internal.Error != nil {
		return wire, nil
	}
	for _, choice := range internal.Choices {
		if choice.Message != nil && (choice.Message.ReasoningSignature != nil || len(choice.Message.ReasoningBlocks) > 0 ||
			len(choice.Message.InlineToolResults) > 0 || len(choice.Message.Images) > 0 || choice.Message.Audio != nil) {
			return wire, nil
		}
	}
	value, err := c.decodeResponse(source, false)
	if err != nil {
		return nil, err
	}
	result, err := relayconvert.ConvertResponse(ctx, c.meta, c.client, value)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(result.Value)
	if err != nil {
		return nil, err
	}
	switch c.client {
	case relayTypes.RelayFormatOpenAI:
		return model.MergeJSONFields(wire, body, "choices")
	case relayTypes.RelayFormatClaude:
		return model.MergeJSONFields(wire, body, "content", "stop_reason", "stop_sequence")
	default:
		wire, err = model.MergeJSONFields(wire, body, "output", "status", "incomplete_details")
		if err == nil {
			c.rememberResponse(wire)
		}
		return wire, err
	}
}

func (ra *relayAttempt) transformRelayKitStream(ctx context.Context, data []byte) ([]byte, error) {
	conversion := ra.relayKit
	if bytes.Equal(bytes.TrimSpace(data), []byte("[DONE]")) {
		return nil, nil
	}
	// Reuse the upstream projection for billing and logs. RelayKit owns
	// downstream serialization and its stream state.
	events, _, err := ra.decodeOutboundStreamEvents(ctx, data)
	if err != nil {
		return nil, err
	}
	for _, event := range events {
		if event.Kind == model.StreamEventKindError && event.Error != nil {
			if wire := conversion.failStream("upstream_stream_error", event.Error.Error()); len(wire) > 0 {
				return wire, fmt.Errorf("%w: %s", errUpstreamStreamError, event.Error.Error())
			}
			return ra.encodeInboundStreamEvents(ctx, events)
		}
	}
	internal := model.InternalResponseFromStreamEvents(events)
	conversion.aggregator.Add(internal)
	if internal != nil && internal.Usage != nil {
		conversion.usage = internal.Usage
	}
	chunk, err := conversion.decodeResponse(data, true)
	if err != nil {
		return nil, err
	}
	converted, err := relayconvert.ConvertStreamResponseChunk(ctx, conversion.meta, conversion.stream, chunk)
	if err != nil {
		return nil, err
	}
	return conversion.encodeStream(converted)
}

func (c *relayKitConversion) rememberResponse(body []byte) {
	c.responseID = gjson.GetBytes(body, "id").String()
	c.responseOutput = json.RawMessage(gjson.GetBytes(body, "output").Raw)
}

func (c *relayKitConversion) encodeStream(events []relayconvert.ResponseResult) ([]byte, error) {
	var output bytes.Buffer
	for _, event := range events {
		value := event.Value
		if envelope, ok := value.(relayconvert.ChatToResponsesStreamEvent); ok {
			value = envelope.Payload
		}
		body, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		switch c.client {
		case relayTypes.RelayFormatOpenAI:
			body, err = sjson.DeleteBytes(body, "usage.billing_usage")
		case relayTypes.RelayFormatClaude:
			if kind := gjson.GetBytes(body, "type").String(); kind != "" {
				fmt.Fprintf(&output, "event: %s\n", kind)
			}
		case relayTypes.RelayFormatOpenAIResponses:
			if err := c.writeResponsesEvent(&output, body); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&output, "data: %s\n\n", body)
	}
	return output.Bytes(), nil
}

// RelayKit emits text deltas for an initially empty message. Responses
// clients need the content part announced before they index into it.
func (c *relayKitConversion) writeResponsesEvent(output *bytes.Buffer, body []byte) error {
	kind := gjson.GetBytes(body, "type").String()
	outputIndex := int(gjson.GetBytes(body, "output_index").Int())
	contentIndex := int(gjson.GetBytes(body, "content_index").Int())
	key := [2]int{outputIndex, contentIndex}
	if c.contentParts == nil {
		c.contentParts = make(map[[2]int]bool)
	}
	switch kind {
	case "response.content_part.added":
		c.contentParts[key] = false
	case "response.content_part.done":
		c.contentParts[key] = true
	case "response.output_text.delta", "response.output_text.annotation.added":
		if _, started := c.contentParts[key]; !started {
			id := gjson.GetBytes(body, "item_id").String()
			part := json.RawMessage(`{"type":"output_text","text":"","annotations":[]}`)
			if err := c.writeContentPart(output, "response.content_part.added", id, key, part); err != nil {
				return err
			}
			c.contentParts[key] = false
		}
	case "response.output_item.done":
		if gjson.GetBytes(body, "item.type").String() == "message" {
			id := gjson.GetBytes(body, "item.id").String()
			for index, part := range gjson.GetBytes(body, "item.content").Array() {
				key := [2]int{outputIndex, index}
				if done, started := c.contentParts[key]; started && !done {
					if err := c.writeContentPart(output, "response.content_part.done", id, key, json.RawMessage(part.Raw)); err != nil {
						return err
					}
				}
				delete(c.contentParts, key)
			}
		}
	case "response.completed", "response.incomplete", "response.failed":
		if kind != "response.failed" {
			c.rememberResponse([]byte(gjson.GetBytes(body, "response").Raw))
		}
		usage, err := json.Marshal(openaiInbound.ConvertUsageToResponses(c.usage))
		if err != nil {
			return err
		}
		body, err = sjson.SetRawBytes(body, "response.usage", usage)
		if err != nil {
			return err
		}
	}
	body, err := sjson.SetBytes(body, "sequence_number", c.sequenceNumber)
	if err != nil {
		return err
	}
	c.sequenceNumber++
	fmt.Fprintf(output, "data: %s\n\n", body)
	return nil
}

func (c *relayKitConversion) writeContentPart(output *bytes.Buffer, kind, id string, indices [2]int, part json.RawMessage) error {
	body, err := json.Marshal(struct {
		Type           string          `json:"type"`
		SequenceNumber int             `json:"sequence_number"`
		ItemID         string          `json:"item_id"`
		OutputIndex    int             `json:"output_index"`
		ContentIndex   int             `json:"content_index"`
		Part           json.RawMessage `json:"part"`
	}{kind, c.sequenceNumber, id, indices[0], indices[1], part})
	if err != nil {
		return err
	}
	c.sequenceNumber++
	fmt.Fprintf(output, "data: %s\n\n", body)
	return nil
}

func (c *relayKitConversion) failStream(code, message string) []byte {
	if c.client != relayTypes.RelayFormatOpenAIResponses {
		return nil
	}
	events, _ := c.stream.FailResponsesStream(code, message, "")
	output, _ := c.encodeStream(events)
	return output
}

func (ra *relayAttempt) finishRelayKitStream(ctx context.Context, contentFiltered bool) error {
	if ctx.Err() != nil {
		return nil
	}
	conversion := ra.relayKit
	var data []byte
	if contentFiltered && conversion.client == relayTypes.RelayFormatOpenAIResponses {
		data = conversion.failStream(
			model.FinishReasonContentFilter.String(),
			"upstream response blocked by content filter (finish_reason=content_filter); please retry your request",
		)
	}
	if len(data) == 0 {
		events, err := relayconvert.FinalizeStreamResponse(ctx, conversion.meta, conversion.stream)
		if err != nil {
			return err
		}
		data, err = conversion.encodeStream(events)
		if err != nil {
			return err
		}
	}
	if conversion.client == relayTypes.RelayFormatOpenAI || conversion.client == relayTypes.RelayFormatOpenAIResponses {
		data = append(data, "data: [DONE]\n\n"...)
	}
	if len(data) == 0 {
		return nil
	}
	writer := ra.getStreamWriter()
	if _, err := writer.Write(data); err != nil {
		return err
	}
	writer.Flush()
	return nil
}
