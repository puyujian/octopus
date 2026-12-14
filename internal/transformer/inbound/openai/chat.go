package openai

import (
	"context"
	"encoding/json"

	"github.com/bestruirui/octopus/internal/transformer/model"
)

type ChatInbound struct {
	streamAggregator model.StreamAggregator
	// storedResponse stores the non-stream response
	storedResponse *model.InternalLLMResponse
}

func (i *ChatInbound) TransformRequest(ctx context.Context, body []byte) (*model.InternalLLMRequest, error) {
	var request model.InternalLLMRequest
	if err := json.Unmarshal(body, &request); err != nil {
		return nil, err
	}
	// O-H2: tag the origin so outbound transformers (raw passthrough,
	// alternation enforcement, schema conversion) can tell a Chat request
	// apart from a Responses request.
	request.RawAPIFormat = model.APIFormatOpenAIChatCompletion
	for j := range request.Tools {
		tool := &request.Tools[j]
		if tool.Type != "custom" || tool.ResponseCustomTool == nil {
			continue
		}
		tool.Type = "responses_custom_tool"
		if f := tool.ResponseCustomTool.Format; f != nil && f.Grammar != nil {
			f.Syntax, f.Definition = f.Grammar.Syntax, f.Grammar.Definition
			f.Grammar = nil
		}
	}
	return &request, nil
}

// Chat includes both cache buckets in prompt_tokens. Keep the separate
// Anthropic counters on the original response for logging and billing.
func chatWireResponse(r *model.InternalLLMResponse) *model.InternalLLMResponse {
	if r == nil || !r.Usage.HasAnthropicCacheSemantic() {
		return r
	}
	wire, usage := *r, *r.Usage
	usage.PromptTokens = usage.EffectiveInputTokens()
	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	if usage.CacheReadInputTokens > 0 {
		var details model.PromptTokensDetails
		if usage.PromptTokensDetails != nil {
			details = *usage.PromptTokensDetails
		}
		details.CachedTokens = usage.CacheReadInputTokens
		usage.PromptTokensDetails = &details
	}
	usage.CacheReadInputTokens, usage.CacheCreationInputTokens = 0, 0
	usage.CacheCreation5mInputTokens, usage.CacheCreation1hInputTokens = 0, 0
	wire.Usage = &usage
	return &wire
}

func (i *ChatInbound) TransformResponse(ctx context.Context, response *model.InternalLLMResponse) ([]byte, error) {
	// Store the response for later retrieval
	i.storedResponse = response

	body, err := json.Marshal(chatWireResponse(response))
	if err != nil {
		return nil, err
	}
	return body, nil
}

func (i *ChatInbound) TransformStream(ctx context.Context, stream *model.InternalLLMResponse) ([]byte, error) {
	if stream.Object == "[DONE]" {
		return []byte("data: [DONE]\n\n"), nil
	}

	// Store the chunk for aggregation
	i.streamAggregator.Add(stream)
	stream = chatWireResponse(stream)

	var body []byte
	var err error

	// Handle the case where choices are empty but we need them to be present as an empty array
	// This is to satisfy some clients (like Cherry Studio) that require choices field to be present
	if stream.Error != nil {
		body, err = json.Marshal(stream.Error)
	} else if len(stream.Choices) == 0 && stream.Object == "chat.completion.chunk" {
		type Alias model.InternalLLMResponse
		aux := &struct {
			*Alias
			Choices []model.Choice `json:"choices"`
		}{
			Alias:   (*Alias)(stream),
			Choices: []model.Choice{},
		}
		body, err = json.Marshal(aux)
	} else {
		body, err = json.Marshal(stream)
	}

	if err != nil {
		return nil, err
	}
	return []byte("data: " + string(body) + "\n\n"), nil
}

func (i *ChatInbound) TransformStreamEvents(ctx context.Context, events []model.StreamEvent) ([]byte, error) {
	stream := model.InternalResponseFromStreamEvents(events)
	if stream == nil {
		return nil, nil
	}
	return i.TransformStream(ctx, stream)
}

// GetInternalResponse returns the complete internal response for logging, statistics, etc.
// For streaming: aggregates all stored stream chunks into a complete response
// For non-streaming: returns the stored response
func (i *ChatInbound) GetInternalResponse(ctx context.Context) (*model.InternalLLMResponse, error) {
	if i.storedResponse != nil {
		return i.storedResponse, nil
	}
	return i.streamAggregator.BuildAndReset(), nil
}
