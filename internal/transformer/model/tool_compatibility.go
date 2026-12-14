package model

import (
	"fmt"
	"strings"
)

// ValidateToolsFor checks what the outbound converter can actually encode.
// Check before channel selection and before normalizing a request in place.
func (r *InternalLLMRequest) ValidateToolsFor(target APIFormat) error {
	if target == APIFormatOpenAIResponse {
		return nil
	}
	for _, tool := range r.Tools {
		switch {
		case tool.Type == "image_generation" && r.RawAPIFormat == APIFormatOpenAIResponse:
			return fmt.Errorf("%s 无法保留 image_generation 工具，请使用 Responses 通道", target)
		case tool.ResponseCustomTool != nil:
			if target != APIFormatOpenAIChatCompletion {
				return fmt.Errorf("%s 无法保留 custom 工具", target)
			}
		case tool.Type == "web_search" || strings.HasPrefix(tool.Type, "web_search_"):
			if target == APIFormatOpenAIChatCompletion {
				return fmt.Errorf("OpenAI Chat 无法保留 web_search 工具")
			}
			if target == APIFormatGeminiContents && len(tool.AnthropicServerSpec) > 0 {
				return fmt.Errorf("Gemini 无法保留 Claude 原生 web_search 工具")
			}
			if search := tool.WebSearch; search != nil {
				if search.ExternalWebAccess != nil && !*search.ExternalWebAccess {
					return fmt.Errorf("%s 无法保留 web_search 的 external_web_access=false 限制", target)
				}
				if target == APIFormatGeminiContents && (len(search.AllowedDomains) > 0 || len(search.BlockedDomains) > 0) {
					return fmt.Errorf("Gemini 无法保留 web_search 的域名限制")
				}
			}
		}
	}
	if target != APIFormatOpenAIChatCompletion {
		for i := range r.Messages {
			for _, call := range r.Messages[i].ToolCalls {
				if call.ResponseCustomToolCall != nil {
					return fmt.Errorf("%s 无法保留 custom 工具调用历史", target)
				}
			}
		}
	}
	return nil
}
