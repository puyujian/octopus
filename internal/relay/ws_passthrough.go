package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bestruirui/octopus/internal/helper"
	dbmodel "github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/relay/stream"
	transformerModel "github.com/bestruirui/octopus/internal/transformer/model"
	openaiOutbound "github.com/bestruirui/octopus/internal/transformer/outbound/openai"
	"github.com/coder/websocket"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type wsPassthroughStats struct {
	ResponseID string
	Model      string
	Usage      *transformerModel.Usage
	RawOutput  json.RawMessage
	Error      *wsUpstreamEventError
}

type wsUpstreamEventError struct {
	Status  int
	Code    string
	Type    string
	Message string
}

func (e *wsUpstreamEventError) Error() string {
	if e == nil {
		return ""
	}
	parts := make([]string, 0, 4)
	if e.Message != "" {
		parts = append(parts, e.Message)
	}
	if e.Code != "" {
		parts = append(parts, "code="+e.Code)
	}
	if e.Type != "" {
		parts = append(parts, "type="+e.Type)
	}
	if e.Status > 0 {
		parts = append(parts, fmt.Sprintf("status=%d", e.Status))
	}
	if len(parts) == 0 {
		return "upstream ws error"
	}
	return strings.Join(parts, ", ")
}

func (ra *relayAttempt) forwardViaWSPassthrough(parent context.Context) (int, error) {
	ctx := ra.startFirstTokenBudget(parent)
	defer ra.closeFirstTokenBudget()

	for redial := false; ; redial = true {
		pc := ra.acquireUpstreamWS(ctx, redial)
		if pc == nil {
			if err := ra.firstTokenTimeoutIfNeeded(ctx, ctx.Err()); err != nil {
				return 0, err
			}
			return -1, nil
		}
		continuation := requiresUpstreamWSContinuation(ra.internalRequest)
		payload, err := ra.buildWSPassthroughRequestPayload()
		if err != nil {
			wsUpstreamPool.Put(pc)
			return 0, err
		}
		ra.metrics.SetTransportRequestPayload(payload, ra.internalRequest.Model)
		err = wsUpstreamPool.SendRaw(ctx, pc, payload)
		if err == nil {
			ra.metrics.UsedWS = true
			ra.metrics.SetWSExecMode(dbmodel.RelayLogWSExecModePassthrough)
			if ra.metrics.WSMode == nil {
				ra.metrics.SetWSMode(defaultWSModeForRequest(ra.internalRequest))
			}
			if redial && ra.metrics.WSRecovery == nil {
				ra.metrics.SetWSRecovery(dbmodel.RelayLogWSRecoveryReconnect)
			}
			var stats *wsPassthroughStats
			stats, err = ra.handleWSPassthroughStream(ctx, pc)
			ra.applyWSPassthroughStats(stats)
		}
		if err == nil {
			ra.recordSuccessfulWSAffinity(pc)
			wsUpstreamPool.Put(pc)
			wsUpstreamPool.RecordWSSuccess(ra.channel.ID)
			return http.StatusOK, nil
		}
		wsUpstreamPool.RemoveConn(pc)
		written := ra.streamPayloadWritten.Load()
		if timeoutErr := ra.firstTokenTimeoutIfNeeded(ctx, err); timeoutErr != nil {
			if continuation && !written && ra.wsReplayState.ShouldUseLocalReplay(ra.internalRequest) {
				return http.StatusConflict, fmt.Errorf("upstream continuation transport unavailable; please restart the conversation")
			}
			return 0, timeoutErr
		}
		if parent.Err() != nil {
			return 0, parent.Err()
		}
		transportFailure := isUpstreamWSConnectionBroken(err) || errors.Is(err, stream.ErrIncompleteUpstreamStream)
		if !written && continuation && isContinuationTransportFailure(err) && (ra.wsSessionID != "" || redial) {
			return http.StatusConflict, fmt.Errorf("upstream continuation transport unavailable; please restart the conversation")
		}
		if !written && transportFailure && !redial {
			continue
		}
		if transportFailure {
			wsUpstreamPool.RecordWSFailure(ra.channel.ID)
			if !written {
				return -1, nil
			}
		}
		var upstreamError *wsUpstreamEventError
		if errors.As(err, &upstreamError) {
			if needsConversationRestart(relayErrorMessage(err)) {
				return http.StatusConflict, err
			}
			if upstreamError.Status >= 400 {
				return upstreamError.Status, err
			}
		}
		return http.StatusBadGateway, err
	}
}

func (ra *relayAttempt) wsReplayPayload(body []byte) ([]byte, error) {
	if ra.wsSessionID == "" || !ra.internalRequest.IsOpenAIExactReplayRequest() {
		return body, nil
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	payload["input"] = ra.internalRequest.OpenAIRawInputItems()
	delete(payload, "previous_response_id")
	delete(payload, "conversation")
	return json.Marshal(payload)
}

func (ra *relayAttempt) buildWSPassthroughRequestPayload() ([]byte, error) {
	body := ra.rawBody
	var err error
	if len(body) == 0 {
		responsesReq := openaiOutbound.ConvertToResponsesRequest(ra.internalRequest)
		body, err = json.Marshal(responsesReq)
		if err != nil {
			return nil, err
		}
	}
	body, err = ra.wsReplayPayload(body)
	if err != nil {
		return nil, err
	}
	body, err = helper.ApplyJSONParamOverrides(body, ra.channel.ParamOverride, ra.groupParamOverride)
	if err != nil {
		return nil, fmt.Errorf("failed to apply parameter override: %w", err)
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	payload["type"] = json.RawMessage(`"response.create"`)
	payload["stream"] = json.RawMessage(`true`)
	delete(payload, "background")
	if ra.internalRequest != nil && strings.TrimSpace(ra.internalRequest.Model) != "" {
		modelBytes, err := json.Marshal(ra.internalRequest.Model)
		if err != nil {
			return nil, err
		}
		payload["model"] = modelBytes
	}
	return json.Marshal(payload)
}

func (ra *relayAttempt) handleWSPassthroughStream(ctx context.Context, pc *pooledConn) (*wsPassthroughStats, error) {
	writer := ra.getStreamWriter()
	stats := &wsPassthroughStats{}
	var startup [][]byte
	writeEvent := func(data []byte) error {
		if err := writeWSPassthroughDownstream(writer, ra.rewriteWSPassthroughDownstreamModel(data)); err != nil {
			return err
		}
		ra.streamPayloadWritten.Store(true)
		return nil
	}

	for {
		msgType, data, err := pc.conn.Read(ctx)
		if err != nil {
			if status := websocket.CloseStatus(err); status == websocket.StatusNormalClosure || status == websocket.StatusGoingAway {
				return stats, stream.ErrIncompleteUpstreamStream
			}
			return stats, fmt.Errorf("ws passthrough read error: %w", err)
		}
		if msgType != websocket.MessageText {
			continue
		}

		ra.metrics.countOutputText(data)
		event := gjson.ParseBytes(data)
		kind := event.Get("type").Str
		observeWSPassthroughEvent(stats, data)
		if stats.Error == nil && (isWSStreamErrorEvent(kind) || kind == "response.incomplete" ||
			kind == "response.cancelled" || kind == "response.canceled") {
			stats.Error = &wsUpstreamEventError{Type: kind, Message: kind}
		}
		if stats.Error != nil {
			if ra.streamPayloadWritten.Load() {
				if err := writeEvent(data); err != nil {
					return stats, err
				}
			}
			return stats, stats.Error
		}

		if !ra.streamPayloadWritten.Load() {
			if isStreamStartupEvent(transformerModel.APIFormatOpenAIResponse, event) {
				startup = append(startup, data)
				continue
			}
			ra.metrics.SetFirstTokenTime(time.Now())
			ra.stopFirstTokenTimer()
			for _, frame := range startup {
				if err := writeEvent(frame); err != nil {
					return stats, err
				}
			}
			startup = nil
		}
		if err := writeEvent(data); err != nil {
			return stats, err
		}
		if isWSPassthroughTerminal(data) {
			return stats, nil
		}
	}
}

func writeWSPassthroughDownstream(writer StreamWriter, out []byte) error {
	if wsWriter, ok := writer.(*WSStreamWriter); ok {
		return wsWriter.writeFrame(out)
	}
	if _, err := writer.Write([]byte("data: " + string(out) + "\n\n")); err != nil {
		return err
	}
	writer.Flush()
	return nil
}

func (ra *relayAttempt) rewriteWSPassthroughDownstreamModel(data []byte) []byte {
	if ra.requestModel == "" || ra.internalRequest.Model == ra.requestModel {
		return data
	}
	if gjson.GetBytes(data, "response.model").Str == ra.internalRequest.Model {
		if rewritten, err := sjson.SetBytes(data, "response.model", ra.requestModel); err == nil {
			return rewritten
		}
	}
	return data
}

func observeWSPassthroughEvent(stats *wsPassthroughStats, data []byte) {
	if stats == nil || len(data) == 0 {
		return
	}
	var event struct {
		Type   string `json:"type"`
		ID     string `json:"id"`
		Model  string `json:"model"`
		Status int    `json:"status"`
		Error  *struct {
			Code    any    `json:"code"`
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
		Response *struct {
			ID     string               `json:"id"`
			Model  string               `json:"model"`
			Status string               `json:"status"`
			Output json.RawMessage      `json:"output"`
			Usage  *responsesUsageEvent `json:"usage"`
			Error  *struct {
				Code    any    `json:"code"`
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"response"`
		Usage *responsesUsageEvent `json:"usage"`
	}
	if err := json.Unmarshal(data, &event); err != nil {
		return
	}
	if event.ID != "" {
		stats.ResponseID = event.ID
	}
	if event.Model != "" {
		stats.Model = event.Model
	}
	if event.Usage != nil {
		stats.Usage = event.Usage.toInternal()
	}
	if event.Error != nil {
		stats.Error = &wsUpstreamEventError{Status: event.Status, Code: normalizeWSUpstreamErrorCode(event.Error.Code), Type: event.Error.Type, Message: event.Error.Message}
	}
	if event.Response != nil {
		if event.Response.ID != "" {
			stats.ResponseID = event.Response.ID
		}
		if event.Response.Model != "" {
			stats.Model = event.Response.Model
		}
		if len(event.Response.Output) > 0 && !bytes.Equal(bytes.TrimSpace(event.Response.Output), []byte("null")) {
			stats.RawOutput = append(json.RawMessage(nil), event.Response.Output...)
		}
		if event.Response.Usage != nil {
			stats.Usage = event.Response.Usage.toInternal()
		}
		if event.Response.Error != nil {
			status := event.Status
			if status == 0 {
				status = http.StatusBadGateway
			}
			stats.Error = &wsUpstreamEventError{Status: status, Code: normalizeWSUpstreamErrorCode(event.Response.Error.Code), Type: event.Response.Error.Type, Message: event.Response.Error.Message}
		}
	}
}

func normalizeWSUpstreamErrorCode(code any) string {
	switch v := code.(type) {
	case string:
		return v
	case float64:
		if v == float64(int64(v)) {
			return fmt.Sprintf("%d", int64(v))
		}
		return fmt.Sprintf("%g", v)
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", v)
	}
}

type responsesUsageEvent struct {
	InputTokens       int64 `json:"input_tokens"`
	InputTokenDetails struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokens       int64 `json:"output_tokens"`
	OutputTokenDetails struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
	TotalTokens int64 `json:"total_tokens"`
}

func (u *responsesUsageEvent) toInternal() *transformerModel.Usage {
	if u == nil {
		return nil
	}
	usage := &transformerModel.Usage{PromptTokens: u.InputTokens, CompletionTokens: u.OutputTokens, TotalTokens: u.TotalTokens}
	if u.InputTokenDetails.CachedTokens > 0 {
		usage.PromptTokensDetails = &transformerModel.PromptTokensDetails{CachedTokens: u.InputTokenDetails.CachedTokens}
	}
	if u.OutputTokenDetails.ReasoningTokens > 0 {
		usage.CompletionTokensDetails = &transformerModel.CompletionTokensDetails{ReasoningTokens: u.OutputTokenDetails.ReasoningTokens}
	}
	return usage
}

func isWSPassthroughTerminal(data []byte) bool {
	var event struct {
		Type     string `json:"type"`
		Response *struct {
			Status string `json:"status"`
		} `json:"response"`
	}
	if err := json.Unmarshal(data, &event); err != nil {
		return false
	}
	if isWSStreamTerminalEvent(event.Type) {
		return true
	}
	if event.Response != nil {
		switch event.Response.Status {
		case "completed", "failed", "incomplete", "cancelled", "canceled":
			return true
		}
	}
	return false
}

func (ra *relayAttempt) applyWSPassthroughStats(stats *wsPassthroughStats) {
	if ra == nil || ra.metrics == nil || stats == nil {
		return
	}
	modelName := strings.TrimSpace(stats.Model)
	if modelName == "" && ra.internalRequest != nil {
		modelName = ra.internalRequest.Model
	}
	resp := &transformerModel.InternalLLMResponse{
		ID:                      stats.ResponseID,
		Object:                  "response",
		Created:                 time.Now().Unix(),
		Model:                   modelName,
		Usage:                   stats.Usage,
		RawResponsesOutputItems: stats.RawOutput,
	}
	ra.metrics.SetInternalResponse(resp, modelName)
}
