package helper

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/tidwall/gjson"
)

var apiVersionSegment = regexp.MustCompile(`(?i)(^|/)v[0-9]+`)

type apiEndpoint struct {
	baseURL string
	path    string
}

var learnedAPIPrefix sync.Map

func LearnedAPIPrefix(baseURL, endpoint string) string {
	prefix, _ := learnedAPIPrefix.Load(apiEndpoint{baseURL, endpoint})
	value, _ := prefix.(string)
	return value
}

// DoUpstreamRequest uses the configured API address first and remembers the
// prefix individually for each endpoint on a versionless address.
func DoUpstreamRequest(client *http.Client, req *http.Request, baseURL string) (*http.Response, error) {
	base, err := url.Parse(baseURL)
	if err != nil || base.Host != req.URL.Host || apiVersionSegment.MatchString(req.URL.Path) {
		return client.Do(req)
	}
	basePath := strings.TrimRight(base.Path, "/")
	endpoint, ok := strings.CutPrefix(req.URL.Path, basePath)
	if !ok || !strings.HasPrefix(endpoint, "/") {
		return client.Do(req)
	}
	key := apiEndpoint{baseURL, endpoint}
	if prefix, known := learnedAPIPrefix.Load(key); known {
		if prefix == "" {
			return client.Do(req)
		}
		learned := req.Clone(req.Context())
		learned.URL.Path = basePath + prefix.(string) + endpoint
		return client.Do(learned)
	}

	response, err := client.Do(req)
	if err != nil {
		return response, err
	}
	if !missingAPIEndpoint(response) {
		if response.StatusCode < 300 {
			learnedAPIPrefix.Store(key, "")
		}
		return response, nil
	}
	if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
		return response, nil
	}
	for _, prefix := range []string{"/v1", "/api/v1"} {
		retry := req.Clone(req.Context())
		retry.URL.Path = basePath + prefix + endpoint
		if req.GetBody != nil {
			retry.Body, err = req.GetBody()
			if err != nil {
				break
			}
		}
		alternative, err := client.Do(retry)
		if err != nil {
			if req.Context().Err() != nil {
				response.Body.Close()
				return nil, err
			}
			break
		}
		if missingAPIEndpoint(alternative) {
			alternative.Body.Close()
			continue
		}
		response.Body.Close()
		if alternative.StatusCode < 300 {
			learnedAPIPrefix.Store(key, prefix)
		}
		return alternative, nil
	}
	return response, nil
}

func missingAPIEndpoint(response *http.Response) bool {
	if response.StatusCode == http.StatusMethodNotAllowed {
		return true
	}
	notFound := response.StatusCode == http.StatusNotFound
	html := response.StatusCode < 300 && strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "text/html")
	if !notFound && !html {
		return false
	}
	reader := bufio.NewReader(response.Body)
	response.Body = struct {
		io.Reader
		io.Closer
	}{reader, response.Body}
	head, _ := reader.Peek(256)
	head = bytes.TrimSpace(bytes.TrimPrefix(head, []byte{0xef, 0xbb, 0xbf}))
	if bytes.HasPrefix(head, []byte("<")) {
		return true
	}
	if !notFound {
		return false
	}
	message := strings.ToLower(strings.TrimSpace(string(head)))
	if gjson.ValidBytes(head) {
		payload := gjson.ParseBytes(head)
		switch payload.Get("error.code").Str {
		case "model_not_found", "previous_response_not_found":
			return false
		}
		for _, path := range []string{"error.message", "message", "detail"} {
			if text := payload.Get(path).Str; text != "" {
				message = strings.ToLower(strings.TrimSpace(text))
				break
			}
		}
	}
	return message == "" || message == "not found" || message == "404" || message == "404 page not found" ||
		strings.Contains(message, "invalid url") || strings.Contains(message, "unsupported endpoint") ||
		strings.Contains(message, "endpoint not found") || strings.Contains(message, "route not found")
}
