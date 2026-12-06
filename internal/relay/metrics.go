package relay

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/bestruirui/octopus/internal/conf"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/price"
	transformerModel "github.com/bestruirui/octopus/internal/transformer/model"
	"github.com/bestruirui/octopus/internal/utils/log"
	"github.com/bestruirui/octopus/internal/utils/tokenizer"
	"github.com/tidwall/gjson"
)

// RelayMetrics 负责最终的日志收集与持久化
type RelayMetrics struct {
	logID        int64
	liveChars    *atomic.Int64
	APIKeyID     int
	RequestModel string
	StartTime    time.Time

	// 首 Token 时间
	FirstTokenTime time.Time

	// 请求和响应内容
	RawRequest       []byte
	InternalRequest  *transformerModel.InternalLLMRequest
	InternalResponse *transformerModel.InternalLLMResponse

	// 统计指标
	ActualModel     string
	Stats           model.StatsMetrics
	ReasoningEffort string
	UsedWS          bool
	WSMode          *model.RelayLogWSMode
	WSExecMode      *model.RelayLogWSExecMode
	WSRecovery      *model.RelayLogWSRecovery

	// TransportInputTokens 为实际发送文本内容的 token 估算（不含内嵌二进制数据），
	// 仅在响应后或日志落盘前延迟计算，避免阻塞发往上游前的热路径。
	TransportInputTokens *int
	BillInputTokens      *int
	CacheReadTokens      *int
	CacheWriteTokens     *int

	transportPayload        []byte
	transportModel          string
	transportTokensComputed bool
}

func NewRelayMetrics(apiKeyID int, requestModel string, rawBody []byte, req *transformerModel.InternalLLMRequest) *RelayMetrics {
	return &RelayMetrics{
		APIKeyID:        apiKeyID,
		RequestModel:    requestModel,
		StartTime:       time.Now(),
		RawRequest:      rawBody,
		InternalRequest: req,
	}
}

func (m *RelayMetrics) SetFirstTokenTime(t time.Time) {
	m.FirstTokenTime = t
	op.RelayLogFirstToken(m.logID, int(t.Sub(m.StartTime).Milliseconds()))
}

func (m *RelayMetrics) countOutputText(data []byte) {
	if m.liveChars == nil {
		return
	}
	event := gjson.ParseBytes(data)
	count := 0
	switch event.Get("type").Str {
	case "response.output_text.delta":
		count = utf8.RuneCountInString(event.Get("delta").Str)
	case "content_block_delta":
		count = utf8.RuneCountInString(event.Get("delta.text").Str)
	default:
		event.Get("choices").ForEach(func(_, choice gjson.Result) bool {
			count += utf8.RuneCountInString(choice.Get("delta.content").Str)
			return true
		})
		event.Get("candidates").ForEach(func(_, candidate gjson.Result) bool {
			candidate.Get("content.parts").ForEach(func(_, part gjson.Result) bool {
				if !part.Get("thought").Bool() {
					count += utf8.RuneCountInString(part.Get("text").Str)
				}
				return true
			})
			return true
		})
	}
	if count > 0 {
		m.liveChars.Add(int64(count))
	}
}

// SetTransportRequestPayload records the final wire payload and extracts
// reasoning_effort immediately without running BPE tokenization on the
// pre-upstream hot path. Token estimation is deferred to EnsureTransportInputTokens
// (invoked at SetInternalResponse / SaveWithChannelStats) after stripping embedded
// binary payloads.
func (m *RelayMetrics) SetTransportRequestPayload(payload []byte, modelName string) {
	if len(payload) == 0 {
		return
	}
	m.transportPayload = payload
	m.transportModel = modelName
	m.transportTokensComputed = false
	m.TransportInputTokens = nil
	m.ReasoningEffort = extractReasoningEffort(payload)
}

// EnsureTransportInputTokens lazily computes TransportInputTokens from the last
// recorded transport payload (stripping embedded binary payloads first).
func (m *RelayMetrics) EnsureTransportInputTokens() {
	if m == nil || m.transportTokensComputed || len(m.transportPayload) == 0 {
		return
	}
	cleaned := op.StripEmbeddedBinaryForTokenCount(m.transportPayload)
	count := tokenizer.CountTokens(cleaned, m.transportModel)
	m.TransportInputTokens = intPtr(count)
	m.transportTokensComputed = true
	m.transportPayload = nil
}

func (m *RelayMetrics) SetWSMode(mode model.RelayLogWSMode) {
	if mode == "" {
		return
	}
	m.WSMode = wsModePtr(mode)
}

func (m *RelayMetrics) SetWSExecMode(mode model.RelayLogWSExecMode) {
	if mode == "" {
		return
	}
	m.WSExecMode = wsExecModePtr(mode)
}

func (m *RelayMetrics) SetWSRecovery(recovery model.RelayLogWSRecovery) {
	if recovery == "" {
		return
	}
	m.WSRecovery = wsRecoveryPtr(recovery)
}

// SetObservedInternalResponse records the upstream response and any real usage/cost
// reported by upstream WITHOUT applying request-side fallback token/cost estimation.
// Stream/passthrough/WS collectors call this so partial-output failures only bill
// upstream-reported usage, while successful attempts explicitly invoke FinalizeUsage.
func (m *RelayMetrics) SetObservedInternalResponse(resp *transformerModel.InternalLLMResponse, actualModel string) {
	if m == nil {
		return
	}
	m.EnsureTransportInputTokens()
	m.InternalResponse = resp
	if trimmed := strings.TrimSpace(actualModel); trimmed != "" {
		m.ActualModel = trimmed
	}

	if resp == nil {
		return
	}

	priceModel := m.effectivePriceModel(actualModel)
	m.Stats.InputToken = 0
	m.Stats.OutputToken = 0
	m.Stats.InputCost = 0
	m.Stats.OutputCost = 0

	if usage := resp.Usage; usage != nil {
		nonCachedInput := usage.BillableNonCachedInput()
		cacheReadTokens := usage.BillableCacheReadInput()
		cacheWriteTokens := usage.BillableCacheWriteInput()

		m.BillInputTokens = intPtr(int(nonCachedInput))
		m.CacheReadTokens = intPtr(int(cacheReadTokens))
		m.CacheWriteTokens = intPtr(int(cacheWriteTokens))
		m.Stats.InputToken = usage.PromptTokens
		m.Stats.OutputToken = usage.CompletionTokens

		if modelPrice := resolveModelPrice(priceModel); modelPrice != nil {
			m.Stats.InputCost = (float64(cacheReadTokens)*modelPrice.CacheRead +
				float64(cacheWriteTokens)*modelPrice.CacheWrite +
				float64(nonCachedInput)*modelPrice.Input) * 1e-6
			m.Stats.OutputCost = float64(usage.CompletionTokens) * modelPrice.Output * 1e-6
		}
	}
}

// SetInternalResponse records a confirmed successful response and applies
// request-side input token/cost fallback when upstream omitted input usage.
func (m *RelayMetrics) SetInternalResponse(resp *transformerModel.InternalLLMResponse, actualModel string) {
	if m == nil {
		return
	}
	m.SetObservedInternalResponse(resp, actualModel)
	if resp == nil {
		return
	}
	m.FinalizeUsage(actualModel)
}

func (m *RelayMetrics) effectivePriceModel(fallbackModel string) string {
	if s := strings.TrimSpace(m.ActualModel); s != "" {
		return s
	}
	if s := strings.TrimSpace(fallbackModel); s != "" {
		return s
	}
	return strings.TrimSpace(m.RequestModel)
}

// FinalizeUsage idempotently computes deferred TransportInputTokens and applies
// input token/cost fallback for successful requests whose upstream response lacked
// usage or could not be parsed (e.g. passthrough with missing/incomplete response or
// non-JSON 2xx compact response). It never overrides upstream-reported input usage
// (including cache-only input where PromptTokens == 0 and CacheRead/CacheWrite > 0).
func (m *RelayMetrics) FinalizeUsage(fallbackModel string) {
	if m == nil {
		return
	}
	m.EnsureTransportInputTokens()

	priceModel := m.effectivePriceModel(fallbackModel)
	if strings.TrimSpace(m.ActualModel) == "" && priceModel != "" {
		m.ActualModel = priceModel
	}

	// Upstream already reported effective input (including cache-only usage).
	if m.InternalResponse != nil && m.InternalResponse.Usage != nil &&
		m.InternalResponse.Usage.EffectiveInputTokens() > 0 {
		return
	}

	// Idempotent guard: already finalized with non-zero input tokens.
	if m.Stats.InputToken > 0 {
		return
	}

	// 降级：上游未上报 input（usage 缺失，或 usage 中输入侧全为 0）时，用请求侧
	// 估算的 TransportInputTokens 兜底，使 input token/费用不为 0；output 无法从
	// 请求侧估算，保持 0。tiktoken 统一用 o200k_base，对 Claude/Gemini 为近似值。
	if m.TransportInputTokens != nil && *m.TransportInputTokens > 0 {
		estimated := int64(*m.TransportInputTokens)
		m.Stats.InputToken = estimated
		m.BillInputTokens = intPtr(int(estimated))
		if modelPrice := resolveModelPrice(priceModel); modelPrice != nil {
			m.Stats.InputCost = float64(estimated) * modelPrice.Input * 1e-6
		}
	}
}

func (m *RelayMetrics) Save(ctx context.Context, success bool, err error, attempts []model.ChannelAttempt) {
	m.SaveWithChannelStats(ctx, success, err, attempts, true)
}

func (m *RelayMetrics) SaveWithChannelStats(ctx context.Context, success bool, err error, attempts []model.ChannelAttempt, updateChannelStats bool) {
	if success {
		m.FinalizeUsage(m.RequestModel)
	} else {
		m.EnsureTransportInputTokens()
	}
	if !success && errors.Is(context.Cause(ctx), op.ErrRelayCanceledByAdmin) {
		err = op.ErrRelayCanceledByAdmin
	}
	duration := time.Since(m.StartTime)
	ftut := int64(0)
	if !m.FirstTokenTime.IsZero() {
		ftut = m.FirstTokenTime.Sub(m.StartTime).Milliseconds()
	}
	tpsLog := model.RelayLog{OutputTokens: int(m.Stats.OutputToken), Ftut: int(ftut), UseTime: int(duration.Milliseconds())}
	tpsLog.PopulateDerivedMetrics()

	globalStats := model.StatsMetrics{
		WaitTime:    duration.Milliseconds(),
		InputToken:  m.Stats.InputToken,
		OutputToken: m.Stats.OutputToken,
		InputCost:   m.Stats.InputCost,
		OutputCost:  m.Stats.OutputCost,
	}
	if success {
		globalStats.RequestSuccess = 1
	} else {
		globalStats.RequestFailed = 1
	}

	channelID, channelName := finalChannel(attempts)
	op.StatsTotalUpdate(globalStats)
	op.StatsHourlyUpdate(globalStats)
	op.StatsDailyUpdate(context.Background(), globalStats)
	op.StatsAPIKeyUpdate(m.APIKeyID, globalStats)
	if updateChannelStats {
		op.StatsChannelUpdate(channelID, globalStats)
	} else {
		updateFinalChannelUsageStats(channelID, globalStats)
	}
	op.StatsSiteModelHourlyRecordAttempts(attempts, m.ActualModel)

	// 上游未上报 usage（或输入侧全为 0）时打告警，便于定位是哪个通道缺失 usage。
	if success && (m.InternalResponse == nil || m.InternalResponse.Usage == nil ||
		m.InternalResponse.Usage.EffectiveInputTokens() == 0) {
		fallbackInput := 0
		if m.TransportInputTokens != nil {
			fallbackInput = *m.TransportInputTokens
		}
		log.Debugw("relay.usage_missing",
			"actual_model", m.ActualModel,
			"channel_id", channelID,
			"channel", channelName,
			"had_usage", m.InternalResponse != nil && m.InternalResponse.Usage != nil,
			"fallback_input_tokens", fallbackInput,
		)
	}

	if conf.AppConfig.Log.Relay.Summary || !success {
		fields := []interface{}{
			"model", m.RequestModel,
			"actual_model", m.ActualModel,
			"channel_id", channelID,
			"channel", channelName,
			"success", success,
			"duration_ms", duration.Milliseconds(),
			"input_token", m.Stats.InputToken,
			"output_token", m.Stats.OutputToken,
			"reasoning_effort", m.ReasoningEffort,
			"tps", tpsLog.TPS,
			"input_cost", m.Stats.InputCost,
			"output_cost", m.Stats.OutputCost,
			"total_cost", m.Stats.InputCost + m.Stats.OutputCost,
			"attempts", len(attempts),
			"ws", m.UsedWS,
		}
		if success {
			log.Infow("relay.complete", fields...)
		} else {
			log.Warnw("relay.complete", fields...)
		}
	}

	m.saveLog(ctx, success, err, duration, attempts, channelID, channelName)
}

func finalChannel(attempts []model.ChannelAttempt) (int, string) {
	var lastID int
	var lastName string
	for i := len(attempts) - 1; i >= 0; i-- {
		a := attempts[i]
		if a.Status == model.AttemptSuccess {
			return a.ChannelID, a.ChannelName
		}
		if a.Status == model.AttemptFailed && lastID == 0 {
			lastID = a.ChannelID
			lastName = a.ChannelName
		}
	}
	return lastID, lastName
}

func (m *RelayMetrics) saveLog(ctx context.Context, success bool, err error, duration time.Duration, attempts []model.ChannelAttempt, channelID int, channelName string) {
	actualModel := m.ActualModel
	if actualModel == "" {
		actualModel = m.RequestModel
	}

	relayLog := model.RelayLog{
		ID:               m.logID,
		Time:             m.StartTime.Unix(),
		RequestModelName: m.RequestModel,
		ChannelName:      channelName,
		ChannelId:        channelID,
		ActualModelName:  actualModel,
		ReasoningEffort:  m.ReasoningEffort,
		UseTime:          int(duration.Milliseconds()),
		Attempts:         attempts,
		TotalAttempts:    len(attempts),
		UsedWS:           m.UsedWS,
	}

	if apiKey, getErr := op.APIKeyGet(m.APIKeyID, ctx); getErr == nil {
		relayLog.RequestAPIKeyName = apiKey.Name
	}

	// 首字时间
	if !m.FirstTokenTime.IsZero() {
		relayLog.Ftut = int(m.FirstTokenTime.Sub(m.StartTime).Milliseconds())
	}

	// Usage：统一从 Stats 读取。Stats 在 SetInternalResponse 中已由上游 usage 填充，
	// 或在 usage 缺失时由 TransportInputTokens 降级填充，确保降级值也写入日志。
	relayLog.InputTokens = int(m.Stats.InputToken)
	relayLog.OutputTokens = int(m.Stats.OutputToken)
	relayLog.Cost = m.Stats.InputCost + m.Stats.OutputCost
	relayLog.TransportInputTokens = m.TransportInputTokens
	relayLog.BillInputTokens = m.BillInputTokens
	relayLog.CacheReadTokens = m.CacheReadTokens
	relayLog.CacheWriteTokens = m.CacheWriteTokens
	relayLog.WSMode = m.WSMode
	relayLog.WSExecMode = m.WSExecMode
	relayLog.WSRecovery = m.WSRecovery

	// 请求内容：优先原始请求体，保留 provider 专有字段（如 Anthropic cache_control）
	if len(m.RawRequest) > 0 {
		relayLog.RequestContent = string(m.RawRequest)
	} else if m.InternalRequest != nil {
		if reqJSON, jsonErr := json.Marshal(m.InternalRequest); jsonErr == nil {
			relayLog.RequestContent = string(reqJSON)
		}
	}

	// 响应内容
	if m.InternalResponse != nil {
		respForLog := m.filterResponseForLog(m.InternalResponse)
		if respJSON, jsonErr := json.Marshal(respForLog); jsonErr == nil {
			relayLog.ResponseContent = string(respJSON)
		}
	}

	// 错误信息
	if err != nil {
		relayLog.Error = err.Error()
	}
	relayLog.Success = success
	relayLog.PopulateDerivedMetrics()

	if logErr := op.RelayLogAdd(ctx, relayLog); logErr != nil {
		log.Warnf("failed to save relay log: %v", logErr)
	}
}

func updateFinalChannelUsageStats(channelID int, metrics model.StatsMetrics) {
	if channelID == 0 {
		return
	}
	usageStats := model.StatsMetrics{
		InputToken:  metrics.InputToken,
		OutputToken: metrics.OutputToken,
		InputCost:   metrics.InputCost,
		OutputCost:  metrics.OutputCost,
	}
	if usageStats.InputToken == 0 && usageStats.OutputToken == 0 && usageStats.InputCost == 0 && usageStats.OutputCost == 0 {
		return
	}
	op.StatsChannelUpdate(channelID, usageStats)
}

func intPtr(value int) *int {
	return &value
}

// resolveModelPrice returns the global price configured for the actual model.
func resolveModelPrice(actualModel string) *model.LLMPrice {
	return price.GetLLMPrice(actualModel)
}

func wsModePtr(value model.RelayLogWSMode) *model.RelayLogWSMode {
	return &value
}

func wsExecModePtr(value model.RelayLogWSExecMode) *model.RelayLogWSExecMode {
	return &value
}

func wsRecoveryPtr(value model.RelayLogWSRecovery) *model.RelayLogWSRecovery {
	return &value
}

// filterResponseForLog 创建响应的浅拷贝，过滤掉 images、MultipleContent 中的图片数据和 Audio.Data 以减少存储压力
func (m *RelayMetrics) filterResponseForLog(resp *transformerModel.InternalLLMResponse) *transformerModel.InternalLLMResponse {
	if resp == nil {
		return nil
	}

	filterMsg := func(msg *transformerModel.Message) *transformerModel.Message {
		if msg == nil {
			return nil
		}
		c := *msg
		c.Images = nil
		if len(c.Content.MultipleContent) > 0 {
			parts := make([]transformerModel.MessageContentPart, 0, len(c.Content.MultipleContent))
			for _, p := range c.Content.MultipleContent {
				if p.Type == "image_url" && p.ImageURL != nil {
					parts = append(parts, transformerModel.MessageContentPart{
						Type:     "image_url",
						ImageURL: &transformerModel.ImageURL{URL: "[image data omitted for storage]"},
					})
				} else {
					parts = append(parts, p)
				}
			}
			c.Content = transformerModel.MessageContent{Content: c.Content.Content, MultipleContent: parts}
		}
		if c.Audio != nil && c.Audio.Data != "" {
			a := *c.Audio
			a.Data = "[audio data omitted for storage]"
			c.Audio = &a
		}
		return &c
	}

	filtered := *resp
	filtered.Choices = make([]transformerModel.Choice, len(resp.Choices))
	for i, choice := range resp.Choices {
		filtered.Choices[i] = choice
		filtered.Choices[i].Message = filterMsg(choice.Message)
		filtered.Choices[i].Delta = filterMsg(choice.Delta)
	}
	return &filtered
}
