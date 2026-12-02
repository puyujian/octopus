package helper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/transformer/outbound"
	"github.com/dlclark/regexp2"
)

const modelFetchUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/132.0.0.0 Safari/537.36"

type modelFetcher func(*http.Client, context.Context, model.Channel, string) ([]string, error)

func FetchModels(ctx context.Context, request model.Channel) ([]string, error) {
	client, err := ChannelHTTPClientWithContext(ctx, &request)
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(request.GetBaseUrl())
	if err != nil || base.Host == "" || (base.Scheme != "http" && base.Scheme != "https") {
		return nil, fmt.Errorf("invalid channel base URL")
	}

	routeTypes := []outbound.OutboundType{request.Type}
	switch request.Type {
	case outbound.OutboundTypeAuto:
		routeTypes = []outbound.OutboundType{request.ModelRoutes.Normalize().FallbackType,
			outbound.OutboundTypeOpenAIChat, outbound.OutboundTypeAnthropic, outbound.OutboundTypeGemini}
	case outbound.OutboundTypeAnthropic, outbound.OutboundTypeGemini:
		routeTypes = append(routeTypes, outbound.OutboundTypeOpenAIChat)
	}
	models, err := probeModelEndpoints(client, ctx, request, base, routeTypes)
	if err != nil {
		return nil, err
	}
	globalFilter, _ := op.SettingGetString(model.SettingKeyModelFilter)
	filters := []string{globalFilter}
	if request.MatchRegex != nil {
		filters = append(filters, *request.MatchRegex)
	}
	return filterFetchedModels(models, filters)
}

func probeModelEndpoints(client *http.Client, ctx context.Context, channel model.Channel, base *url.URL, routeTypes []outbound.OutboundType) ([]string, error) {
	fetchers := make([]modelFetcher, 0, len(routeTypes))
	seen := make(map[outbound.OutboundType]bool)
	for _, routeType := range routeTypes {
		fetch := fetchOpenAIModels
		switch routeType {
		case outbound.OutboundTypeAnthropic:
			fetch = fetchAnthropicModels
		case outbound.OutboundTypeGemini:
			fetch = fetchGeminiModels
		default:
			routeType = outbound.OutboundTypeOpenAIChat
		}
		if !seen[routeType] {
			seen[routeType] = true
			fetchers = append(fetchers, fetch)
		}
	}
	paths := []string{"models"}
	if !apiVersionSegment.MatchString(base.Path) {
		paths = append(paths, "v1/models", "api/v1/models", "v1beta/models")
	}
	var configuredErr error
	for pathIndex, path := range paths {
		endpoint := base.JoinPath(path).String()
		for protocolIndex, fetch := range fetchers {
			models, err := fetch(client, ctx, channel, endpoint)
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if len(models) > 0 {
				return models, nil
			}
			if pathIndex == 0 && protocolIndex == 0 {
				configuredErr = err
			}
			var transportErr *url.Error
			if errors.As(err, &transportErr) {
				return nil, err
			}
		}
	}
	// Only the configured endpoint can report a successful empty model list.
	return []string{}, configuredErr
}

func filterFetchedModels(models []string, filters []string) ([]string, error) {
	for _, filter := range filters {
		if filter == "" {
			continue
		}
		re, err := regexp2.Compile(filter, regexp2.ECMAScript)
		if err != nil {
			return nil, err
		}
		matchedModels := make([]string, 0, len(models))
		for _, name := range models {
			matched, err := re.MatchString(name)
			if err != nil {
				return nil, err
			}
			if matched {
				matchedModels = append(matchedModels, name)
			}
		}
		models = matchedModels
	}
	return models, nil
}

// refer: https://platform.openai.com/docs/api-reference/models/list
func fetchOpenAIModels(client *http.Client, ctx context.Context, request model.Channel, endpoint string) ([]string, error) {
	req, _ := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		endpoint,
		nil,
	)
	applyDefaultModelRequestHeaders(req, request)
	req.Header.Set("Authorization", "Bearer "+request.GetChannelKey().ChannelKey)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var result struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := decodeModelJSONResponse(resp, &result); err != nil {
		return nil, err
	}

	if result.Data == nil {
		return nil, fmt.Errorf("upstream response has no data model list")
	}
	models := make([]string, 0, len(result.Data))
	for _, m := range result.Data {
		if m.ID != "" {
			models = append(models, m.ID)
		}
	}
	return models, nil
}

// refer: https://ai.google.dev/api/models
func fetchGeminiModels(client *http.Client, ctx context.Context, request model.Channel, endpoint string) ([]string, error) {
	var allModels []string
	pageToken := ""

	for {
		req, _ := http.NewRequestWithContext(
			ctx,
			http.MethodGet,
			endpoint,
			nil,
		)
		applyDefaultModelRequestHeaders(req, request)
		req.Header.Set("X-Goog-Api-Key", request.GetChannelKey().ChannelKey)
		if pageToken != "" {
			q := req.URL.Query()
			q.Add("pageToken", pageToken)
			req.URL.RawQuery = q.Encode()
		}

		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}

		var result model.GeminiModelList
		if err := decodeModelJSONResponse(resp, &result); err != nil {
			resp.Body.Close()
			return nil, err
		}
		resp.Body.Close()

		if result.Models == nil {
			return nil, fmt.Errorf("upstream response has no Gemini model list")
		}
		for _, m := range result.Models {
			name := strings.TrimPrefix(m.Name, "models/")
			if name != "" {
				allModels = append(allModels, name)
			}
		}

		if result.NextPageToken == "" {
			break
		}
		pageToken = result.NextPageToken
	}
	return allModels, nil
}

// refer: https://platform.claude.com/docs
func fetchAnthropicModels(client *http.Client, ctx context.Context, request model.Channel, endpoint string) ([]string, error) {
	var allModels []string
	var afterID string
	for {
		req, _ := http.NewRequestWithContext(
			ctx,
			http.MethodGet,
			endpoint,
			nil,
		)
		applyDefaultModelRequestHeaders(req, request)
		req.Header.Set("X-Api-Key", request.GetChannelKey().ChannelKey)
		req.Header.Set("Anthropic-Version", "2023-06-01")
		q := req.URL.Query()
		if afterID != "" {
			q.Set("after_id", afterID)
		}
		req.URL.RawQuery = q.Encode()

		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}

		var result model.AnthropicModelList
		if err := decodeModelJSONResponse(resp, &result); err != nil {
			resp.Body.Close()
			return nil, err
		}
		resp.Body.Close()

		if result.Data == nil {
			return nil, fmt.Errorf("upstream response has no Anthropic model list")
		}
		for _, m := range result.Data {
			if m.ID != "" {
				allModels = append(allModels, m.ID)
			}
		}

		if !result.HasMore {
			break
		}

		afterID = result.LastID
	}
	return allModels, nil
}

func applyDefaultModelRequestHeaders(req *http.Request, request model.Channel) {
	if req == nil {
		return
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", modelFetchUserAgent)
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json, text/plain, */*")
	}
	if req.Header.Get("Accept-Language") == "" {
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	}
	for _, header := range request.CustomHeader {
		if value, ok := header.ResolveValue(nil); ok && header.HeaderKey != "" {
			req.Header.Set(header.HeaderKey, value)
		}
	}
}

func decodeModelJSONResponse(resp *http.Response, result any) error {
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return formatModelHTTPError(resp.StatusCode, resp.Header.Get("Content-Type"), bodyBytes)
	}
	if len(bodyBytes) == 0 {
		return nil
	}
	if err := json.Unmarshal(bodyBytes, result); err != nil {
		if summary := extractModelHTMLResponseSummary(resp.Header.Get("Content-Type"), bodyBytes); summary != "" {
			return fmt.Errorf("decode response failed: %s", summary)
		}
		return fmt.Errorf("decode response failed: %w", err)
	}
	return nil
}

func formatModelHTTPError(statusCode int, contentType string, bodyBytes []byte) error {
	if payload, ok := parseModelErrorPayload(bodyBytes); ok {
		if message := extractModelErrorMessage(payload); message != "" {
			return fmt.Errorf("http %d: %s", statusCode, message)
		}
	}
	if summary := extractModelHTMLResponseSummary(contentType, bodyBytes); summary != "" {
		return fmt.Errorf("http %d: %s", statusCode, summary)
	}
	return fmt.Errorf("http %d: %s", statusCode, strings.TrimSpace(string(bodyBytes)))
}

func parseModelErrorPayload(bodyBytes []byte) (map[string]any, bool) {
	if len(bodyBytes) == 0 {
		return map[string]any{}, true
	}
	var payload map[string]any
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		return nil, false
	}
	return payload, true
}

func extractModelErrorMessage(payload map[string]any) string {
	if payload == nil {
		return ""
	}
	if message, ok := payload["message"].(string); ok && strings.TrimSpace(message) != "" {
		return strings.TrimSpace(message)
	}
	if message, ok := payload["msg"].(string); ok && strings.TrimSpace(message) != "" {
		return strings.TrimSpace(message)
	}
	if errorPayload, ok := payload["error"].(map[string]any); ok {
		if message, ok := errorPayload["message"].(string); ok && strings.TrimSpace(message) != "" {
			return strings.TrimSpace(message)
		}
	}
	return ""
}

func extractModelHTMLResponseSummary(contentType string, bodyBytes []byte) string {
	body := strings.TrimSpace(string(bodyBytes))
	if body == "" {
		return ""
	}
	lowered := strings.ToLower(body)
	loweredContentType := strings.ToLower(contentType)
	if !strings.Contains(loweredContentType, "text/html") && !strings.Contains(lowered, "<html") && !strings.Contains(lowered, "<!doctype") {
		if strings.Contains(lowered, "just a moment") {
			return "Just a moment..."
		}
		return ""
	}
	if start := strings.Index(lowered, "<title>"); start >= 0 {
		start += len("<title>")
		if end := strings.Index(lowered[start:], "</title>"); end >= 0 {
			title := strings.TrimSpace(body[start : start+end])
			if pipe := strings.Index(title, "|"); pipe >= 0 {
				title = strings.TrimSpace(title[:pipe])
			}
			if title != "" {
				return title
			}
		}
	}
	if strings.Contains(lowered, "just a moment") {
		return "Just a moment..."
	}
	if strings.Contains(lowered, "cloudflare tunnel error") {
		return "Cloudflare Tunnel error"
	}
	if strings.Contains(lowered, "cloudflare") {
		return "Cloudflare challenge"
	}
	return ""
}
