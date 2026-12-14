package outbound

import (
	"fmt"

	"github.com/bestruirui/octopus/internal/transformer/model"
	outAnthropic "github.com/bestruirui/octopus/internal/transformer/outbound/anthropic"
	"github.com/bestruirui/octopus/internal/transformer/outbound/gemini"
	"github.com/bestruirui/octopus/internal/transformer/outbound/openai"
	"github.com/bestruirui/octopus/internal/transformer/outbound/volcengine"
)

type OutboundType int

const (
	OutboundTypeOpenAIChat OutboundType = iota
	OutboundTypeOpenAIResponse
	OutboundTypeAnthropic
	OutboundTypeGemini
	OutboundTypeVolcengine
	OutboundTypeOpenAIEmbedding
	// OutboundTypeAuto is a persisted channel configuration mode. It must be
	// resolved to one of the concrete outbound types before calling Get.
	OutboundTypeAuto
)

func (t OutboundType) IsConcrete() bool {
	switch t {
	case OutboundTypeOpenAIChat,
		OutboundTypeOpenAIResponse,
		OutboundTypeAnthropic,
		OutboundTypeGemini,
		OutboundTypeVolcengine,
		OutboundTypeOpenAIEmbedding:
		return true
	default:
		return false
	}
}

func (t OutboundType) Valid() bool {
	return t.IsConcrete() || t == OutboundTypeAuto
}

// EmbeddingChannelTypes 定义支持 embedding 请求的 channel 类型集合
var EmbeddingChannelTypes = map[OutboundType]bool{
	OutboundTypeOpenAIEmbedding: true,
}

// ChatChannelTypes 定义支持 chat 请求的 channel 类型集合
var ChatChannelTypes = map[OutboundType]bool{
	OutboundTypeOpenAIChat:     true,
	OutboundTypeOpenAIResponse: true,
	OutboundTypeAnthropic:      true,
	OutboundTypeGemini:         true,
	OutboundTypeVolcengine:     true,
}

// IsEmbeddingChannelType 判断 channel 类型是否支持 embedding 请求
func IsEmbeddingChannelType(channelType OutboundType) bool {
	return EmbeddingChannelTypes[channelType]
}

// IsChatChannelType 判断 channel 类型是否支持 chat 请求
func IsChatChannelType(channelType OutboundType) bool {
	return ChatChannelTypes[channelType]
}

var outboundFactories = map[OutboundType]func() model.Outbound{
	OutboundTypeOpenAIChat:      func() model.Outbound { return &openai.ChatOutbound{} },
	OutboundTypeOpenAIResponse:  func() model.Outbound { return &openai.ResponseOutbound{} },
	OutboundTypeOpenAIEmbedding: func() model.Outbound { return &openai.EmbeddingOutbound{} },
	OutboundTypeAnthropic:       func() model.Outbound { return &outAnthropic.MessageOutbound{} },
	OutboundTypeGemini:          func() model.Outbound { return &gemini.MessagesOutbound{} },
	OutboundTypeVolcengine:      func() model.Outbound { return &volcengine.ResponseOutbound{} },
}

func Get(outboundType OutboundType) model.Outbound {
	if factory, ok := outboundFactories[outboundType]; ok {
		return factory()
	}
	return nil
}

func (t OutboundType) ValidateTools(req *model.InternalLLMRequest) error {
	if t != OutboundTypeOpenAIResponse && req.HasOpenAIResponsesPassthrough() {
		return fmt.Errorf("当前请求包含 OpenAI Responses 原生工具，仅支持 OpenAI Responses 通道直通")
	}
	switch t {
	case OutboundTypeOpenAIChat:
		return req.ValidateToolsFor(model.APIFormatOpenAIChatCompletion)
	case OutboundTypeAnthropic:
		return req.ValidateToolsFor(model.APIFormatAnthropicMessage)
	case OutboundTypeGemini:
		return req.ValidateToolsFor(model.APIFormatGeminiContents)
	}
	return nil
}
