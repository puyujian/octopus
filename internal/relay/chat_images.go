package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bestruirui/octopus/internal/transformer/model"
	"github.com/bestruirui/octopus/internal/transformer/outbound"
)

func (ra *relayAttempt) isChatImagesRequest() bool {
	return ra.internalRequest.RawAPIFormat == model.APIFormatOpenAIChatCompletion &&
		strings.HasPrefix(ra.internalRequest.Model, "gpt-image-") &&
		(ra.channel.Type == outbound.OutboundTypeOpenAIChat || ra.channel.Type == outbound.OutboundTypeOpenAIResponse)
}

// GPT image models use the Images API even when the client speaks Chat.
// Request a complete image upstream, then emit Chat JSON or terminal SSE chunks.
func (ra *relayAttempt) forwardChatImages(ctx context.Context) (int, error) {
	payload, err := chatImagesPayload(ra.rawBody, ra.internalRequest)
	if err != nil {
		return http.StatusBadRequest, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	u, err := url.Parse(strings.TrimRight(ra.channel.GetBaseUrl(), "/"))
	if err != nil {
		return 0, err
	}
	u.Path += "/images/generations"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	if err := ra.applyParamOverride(req); err != nil {
		return 0, err
	}
	copyHeadersToUpstream(req, ra.c, ra.channel, ra.usedKey.ChannelKey, "application/json", false)
	req.Header.Set("Accept", "application/json")
	response, err := ra.sendRequest(req)
	if err != nil {
		return 0, fmt.Errorf("failed to send image request: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		ra.retryAfter = parseRetryAfter(response.Header.Get("Retry-After"))
		body, _ := io.ReadAll(io.LimitReader(response.Body, imagesUpstreamErrorBodyLimit))
		return normalizeUpstreamStatusCode(response.StatusCode, string(body)), &imagesUpstreamError{statusCode: response.StatusCode, body: string(body)}
	}
	var imageResponse struct {
		Created      int64  `json:"created"`
		OutputFormat string `json:"output_format"`
		Data         []struct {
			URL     string `json:"url"`
			B64JSON string `json:"b64_json"`
		} `json:"data"`
		Usage *struct {
			InputTokens        int64                      `json:"input_tokens"`
			OutputTokens       int64                      `json:"output_tokens"`
			InputTokensDetails *model.PromptTokensDetails `json:"input_tokens_details"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(response.Body).Decode(&imageResponse); err != nil {
		if timeoutErr := ra.firstTokenTimeoutIfNeeded(ctx, err); timeoutErr != nil {
			return 0, timeoutErr
		}
		return 0, fmt.Errorf("failed to decode image response: %w", err)
	}
	var images []string
	format := imageResponse.OutputFormat
	if format == "" {
		format, _ = payload["output_format"].(string)
	}
	if format == "" {
		format = "png"
	}
	if format == "jpg" {
		format = "jpeg"
	}
	for _, image := range imageResponse.Data {
		imageURL := image.URL
		if image.B64JSON != "" {
			imageURL = "data:image/" + format + ";base64," + image.B64JSON
		}
		if imageURL != "" {
			images = append(images, "![image]("+imageURL+")")
		}
	}
	if len(images) == 0 {
		return 0, fmt.Errorf("upstream image response contains no images")
	}
	content := strings.Join(images, "\n\n")
	finish := "stop"
	chat := &model.InternalLLMResponse{
		ID: fmt.Sprintf("chatcmpl-image-%d", time.Now().UnixNano()), Object: "chat.completion",
		Created: imageResponse.Created, Model: ra.internalRequest.Model,
		Choices: []model.Choice{{Index: 0, Message: &model.Message{Role: "assistant", Content: model.MessageContent{Content: &content}}, FinishReason: &finish}},
	}
	if imageResponse.Usage != nil {
		u := imageResponse.Usage
		chat.Usage = &model.Usage{PromptTokens: u.InputTokens, CompletionTokens: u.OutputTokens,
			TotalTokens: u.InputTokens + u.OutputTokens, PromptTokensDetails: u.InputTokensDetails}
	}
	ra.metrics.SetFirstTokenTime(time.Now())
	ra.stopFirstTokenTimer()
	// Keep image bytes out of relay_logs, as on the native Images endpoint.
	logResponse := *chat
	omitted := "[image data omitted for storage]"
	logResponse.Choices = []model.Choice{{Index: 0, Message: &model.Message{Role: "assistant", Content: model.MessageContent{Content: &omitted}}, FinishReason: &finish}}
	ra.metrics.SetObservedInternalResponse(&logResponse, ra.internalRequest.Model)
	ra.responseCollected.Store(true)
	if err := ra.writeChatImagesResponse(ctx, chat); err != nil {
		return 0, err
	}
	return response.StatusCode, nil
}

func chatImagesPayload(raw []byte, request *model.InternalLLMRequest) (map[string]any, error) {
	var original map[string]any
	if err := json.Unmarshal(raw, &original); err != nil {
		return nil, err
	}
	payload := map[string]any{"model": request.Model, "stream": false}
	for _, key := range []string{"n", "size", "quality", "output_format", "output_compression", "background", "moderation", "response_format", "user"} {
		if value, ok := original[key]; ok {
			payload[key] = value
		}
	}
	var text []string
	for _, message := range request.Messages {
		if message.Content.Content != nil {
			text = append(text, *message.Content.Content)
		}
		for _, part := range message.Content.MultipleContent {
			if part.Type != "text" {
				return nil, fmt.Errorf("chat image generation requires text content; image inputs require /v1/images/edits")
			}
			if part.Text != nil {
				text = append(text, *part.Text)
			}
		}
	}
	prompt := strings.TrimSpace(strings.Join(text, "\n\n"))
	if prompt == "" {
		return nil, fmt.Errorf("image prompt is required")
	}
	payload["prompt"] = prompt
	return payload, nil
}

func (ra *relayAttempt) writeChatImagesResponse(ctx context.Context, response *model.InternalLLMResponse) error {
	ra.heartbeat.Hand()
	if ra.internalRequest.Stream == nil || !*ra.internalRequest.Stream {
		body, err := ra.inAdapter.TransformResponse(ctx, response)
		if err != nil {
			return err
		}
		ra.c.Data(http.StatusOK, "application/json", body)
		return nil
	}
	ra.c.Header("Content-Type", "text/event-stream")
	ra.c.Header("Cache-Control", "no-cache")
	ra.c.Header("X-Accel-Buffering", "no")
	chunk := *response
	chunk.Object = "chat.completion.chunk"
	chunk.Usage = nil
	chunk.Choices = []model.Choice{{Index: 0, Delta: response.Choices[0].Message}}
	finish := "stop"
	terminal := chunk
	terminal.Choices = []model.Choice{{Index: 0, Delta: &model.Message{}, FinishReason: &finish}}
	chunks := []*model.InternalLLMResponse{&chunk, &terminal}
	if ra.internalRequest.StreamOptions != nil && ra.internalRequest.StreamOptions.IncludeUsage {
		usage := chunk
		usage.Choices = nil
		usage.Usage = response.Usage
		chunks = append(chunks, &usage)
	}
	chunks = append(chunks, &model.InternalLLMResponse{Object: "[DONE]"})
	for _, chunk := range chunks {
		body, err := ra.inAdapter.TransformStream(ctx, chunk)
		if err != nil {
			return err
		}
		writer := ra.getStreamWriter()
		n, err := writer.Write(body)
		if n > 0 {
			ra.streamPayloadWritten.Store(true)
		}
		if err != nil {
			return err
		}
		writer.Flush()
	}
	return nil
}
