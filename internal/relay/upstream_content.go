package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/bestruirui/octopus/internal/transformer/model"
)

var errEmptyUpstreamResponse = errors.New("upstream returned an empty response")

// Check non-streaming bodies before forwarding their bytes. Keep the body and
// its Close hook intact for the adapter and the caller's normal cleanup.
func validateUpstreamResponseBody(response *http.Response) error {
	if response == nil || response.Body == nil {
		return errEmptyUpstreamResponse
	}
	prefix := make([]byte, 512)
	n, err := io.ReadFull(response.Body, prefix)
	prefix = prefix[:n]
	original := response.Body
	response.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(prefix), original), original}
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return fmt.Errorf("failed to read upstream response: %w", err)
	}
	contentType := response.Header.Get("Content-Type")
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(prefix, []byte{0xef, 0xbb, 0xbf}))
	if strings.Contains(strings.ToLower(contentType), "text/html") || bytes.HasPrefix(trimmed, []byte("<")) {
		return fmt.Errorf("upstream returned HTML/XML instead of JSON (status=%d, content-type=%q); possible maintenance or gateway page", response.StatusCode, contentType)
	}
	if err != nil && emptyJSONBody(trimmed) {
		return errEmptyUpstreamResponse
	}
	return nil
}

func emptyJSONBody(body []byte) bool {
	if len(body) == 0 || bytes.Equal(body, []byte("null")) {
		return true
	}
	if len(body) < 2 {
		return false
	}
	first, last := body[0], body[len(body)-1]
	return (first == '{' && last == '}' || first == '[' && last == ']') &&
		len(bytes.TrimSpace(body[1:len(body)-1])) == 0
}

func (ra *relayAttempt) decodeUpstreamResponse(ctx context.Context, response *http.Response) (*model.InternalLLMResponse, error) {
	decoded, err := ra.outAdapter.TransformResponse(ctx, response)
	if err != nil {
		return nil, fmt.Errorf("failed to transform outbound response: %w", err)
	}
	if decoded == nil {
		return nil, errEmptyUpstreamResponse
	}
	if decoded.IsChatResponse() || decoded.IsEmbeddingResponse() || decoded.Error != nil || len(decoded.WebSearchCalls) > 0 {
		return decoded, nil
	}
	// Responses may return an ID for a background request before there is
	// output, or carry provider-specific items only in the original array.
	rawOutput := bytes.TrimSpace(decoded.RawResponsesOutputItems)
	if (decoded.APIFormat == model.APIFormatOpenAIResponse && decoded.ID != "") ||
		(len(rawOutput) > 0 && !emptyJSONBody(rawOutput)) {
		return decoded, nil
	}
	return nil, errEmptyUpstreamResponse
}
