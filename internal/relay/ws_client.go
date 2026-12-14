package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bestruirui/octopus/internal/apperror"
	"github.com/bestruirui/octopus/internal/channelroute"
	dbmodel "github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/relay/balancer"
	"github.com/bestruirui/octopus/internal/transformer/inbound"
	transformerModel "github.com/bestruirui/octopus/internal/transformer/model"
	"github.com/bestruirui/octopus/internal/transformer/outbound"
	"github.com/bestruirui/octopus/internal/utils/log"
	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"
)

const (
	wsClientMaxAge    = 60 * time.Minute
	wsClientReadLimit = 16 * 1024 * 1024 // 16MB per message
)

var (
	downstreamWSMu           sync.Mutex
	downstreamWSConns        = make(map[*websocket.Conn]context.CancelFunc)
	downstreamWSShuttingDown bool
)

// ResetDownstreamWSShutdown re-enables downstream WebSocket registration when
// starting (or restarting in tests) the HTTP server.
func ResetDownstreamWSShutdown() {
	downstreamWSMu.Lock()
	downstreamWSShuttingDown = false
	downstreamWSMu.Unlock()
}

// registerDownstreamWSConn tracks a hijacked downstream WebSocket connection.
// If server shutdown has already begun, it immediately cancels and closes the
// connection and returns false so late-upgraded sockets cannot escape shutdown.
func registerDownstreamWSConn(conn *websocket.Conn, cancel context.CancelFunc) bool {
	if conn == nil {
		return false
	}
	downstreamWSMu.Lock()
	if downstreamWSShuttingDown {
		downstreamWSMu.Unlock()
		if cancel != nil {
			cancel()
		}
		_ = conn.CloseNow()
		return false
	}
	downstreamWSConns[conn] = cancel
	downstreamWSMu.Unlock()
	return true
}

func unregisterDownstreamWSConn(conn *websocket.Conn) {
	if conn == nil {
		return
	}
	downstreamWSMu.Lock()
	delete(downstreamWSConns, conn)
	downstreamWSMu.Unlock()
}

// CloseDownstreamWSConnections latches shutdown state (rejecting any late
// registrations immediately), then cancels and closes all active hijacked
// downstream WebSocket connections concurrently during server shutdown.
// It intentionally uses CloseNow (rather than coder/websocket's Close, which holds
// closeMu for up to 5-10s waiting on unresponsive peers and cannot be canceled via ctx)
// so shutdown stays strictly within the caller's deadline budget.
func CloseDownstreamWSConnections(ctx context.Context) {
	downstreamWSMu.Lock()
	downstreamWSShuttingDown = true
	type connEntry struct {
		conn   *websocket.Conn
		cancel context.CancelFunc
	}
	snapshot := make([]connEntry, 0, len(downstreamWSConns))
	for conn, cancel := range downstreamWSConns {
		snapshot = append(snapshot, connEntry{conn: conn, cancel: cancel})
		delete(downstreamWSConns, conn)
	}
	downstreamWSMu.Unlock()

	if len(snapshot) == 0 {
		return
	}

	if ctx == nil {
		ctx = context.Background()
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		for _, item := range snapshot {
			if item.cancel != nil {
				item.cancel()
			}
			if item.conn == nil {
				continue
			}
			wg.Add(1)
			go func(conn *websocket.Conn) {
				defer wg.Done()
				_ = conn.CloseNow()
			}(item.conn)
		}
		wg.Wait()
	}()

	select {
	case <-done:
	case <-ctx.Done():
	}
}

type wsRelayResult struct {
	Success           bool
	ResponseID        string
	ResetConversation bool
	Written           bool
	Canceled          bool
	Err               error
	PublicError       *wsPublicError
}

// HandleWSResponse handles WebSocket upgrade for /v1/responses.
func HandleWSResponse(c *gin.Context) {
	conn, err := websocket.Accept(c.Writer, c.Request, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Allow cross-origin
	})
	if err != nil {
		log.Warnf("websocket upgrade failed: %v", err)
		return
	}
	defer conn.CloseNow()

	conn.SetReadLimit(wsClientReadLimit)

	clientCtx, disconnected := context.WithCancel(c.Request.Context())
	defer disconnected()
	if !registerDownstreamWSConn(conn, disconnected) {
		return
	}
	defer unregisterDownstreamWSConn(conn)
	ctx, cancel := context.WithTimeout(clientCtx, wsClientMaxAge)
	defer cancel()

	apiKeyID := c.GetInt("api_key_id")

	log.Debugf("ws client connected (apikey=%d)", apiKeyID)

	downstreamSessionID := nextWSConnID()
	defer wsUpstreamPool.closeSession(downstreamSessionID)
	headers := c.Request.Header.Clone()
	var conversationState *wsConversationState

	// Keep reading control frames and detect disconnects during an upstream turn.
	messages := make(chan []byte, 1)
	go func() {
		defer disconnected()
		for {
			msgType, data, err := conn.Read(clientCtx)
			if err != nil {
				log.Debugf("ws client disconnected (apikey=%d): %v", apiKeyID, err)
				return
			}
			if msgType == websocket.MessageText {
				select {
				case messages <- data:
				case <-clientCtx.Done():
					return
				}
			}
		}
	}()

	for {
		var data []byte
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) && clientCtx.Err() == nil {
				writeWSError(clientCtx, conn, 400, "websocket_connection_limit_reached",
					"Responses websocket connection limit reached (60 minutes). Create a new websocket connection to continue.")
				conn.Close(websocket.StatusNormalClosure, "connection limit reached")
			}
			return
		case data = <-messages:
		}

		var msg struct {
			Type     string          `json:"type"`
			Generate json.RawMessage `json:"generate"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			writeWSError(ctx, conn, 400, "invalid_request", "Failed to parse message")
			continue
		}

		if msg.Type == "response.interrupt" {
			continue
		}
		if msg.Type != "response.create" {
			writeWSError(ctx, conn, 400, "invalid_request",
				fmt.Sprintf("Unknown message type: %s", msg.Type))
			continue
		}

		key, err := op.APIKeyGet(apiKeyID, ctx)
		if err != nil {
			writeWSError(ctx, conn, http.StatusUnauthorized, apperror.CodeAuthInvalidToken, "Invalid API key")
			continue
		}
		if retryAfter, err := op.APIKeyCheck(key, string(msg.Generate) != "false"); err != nil {
			event := wsErrorEvent(apperror.Status(err), apperror.Code(err), apperror.Message(err))
			if retryAfter > 0 {
				event["headers"] = map[string]string{"retry-after": strconv.Itoa(retryAfter)}
			}
			if err := writeWSEvent(ctx, conn, event); err != nil {
				return
			}
			continue
		}
		conversationState = processWSResponseCreate(ctx, conn, data, apiKeyID, key.SupportedModels, downstreamSessionID, headers, conversationState)
	}
}

func processWSResponseCreate(
	ctx context.Context,
	conn *websocket.Conn,
	data []byte,
	apiKeyID int,
	supportedModels string,
	downstreamSessionID string,
	headers http.Header,
	conversationState *wsConversationState,
) *wsConversationState {
	var reqBody map[string]json.RawMessage
	if err := json.Unmarshal(data, &reqBody); err != nil {
		writeWSError(ctx, conn, 400, "invalid_request", "Failed to parse request body")
		return conversationState
	}

	// Remove WS-only fields
	delete(reqBody, "type")
	requestModel := strings.TrimSpace(extractWSRequestModel(reqBody))
	allowStoredRestore := wsRequestExplicitlyRequestsContinuation(reqBody)
	requestedPreviousResponseID := ""
	if raw, ok := reqBody["previous_response_id"]; ok && len(raw) > 0 {
		_ = json.Unmarshal(raw, &requestedPreviousResponseID)
		requestedPreviousResponseID = strings.TrimSpace(requestedPreviousResponseID)
	}
	hadLocalState := conversationState != nil
	conversationState = resolveWSConversationState(apiKeyID, requestModel, conversationState, allowStoredRestore, downstreamSessionID)
	hasResolvedState := conversationState != nil
	resolvedLastResponseID := ""
	if conversationState != nil {
		resolvedLastResponseID = strings.TrimSpace(conversationState.LastResponseID)
	}
	log.Debugf("ws response.create state resolved (apikey=%d, request_model=%s, requested_prev=%s, explicit_continuation=%t, had_local_state=%t, resolved_state=%t, resolved_last_response_id=%s)",
		apiKeyID, requestModel, requestedPreviousResponseID, allowStoredRestore, hadLocalState, hasResolvedState, resolvedLastResponseID)
	if conversationState != nil {
		conversationState.DownstreamSessionID = downstreamSessionID
	}
	rewriteWSPreviousResponseID(reqBody, conversationState)
	preferredSticky := wsConversationStateToSticky(conversationState)
	if preferredSticky == nil && requestedPreviousResponseID != "" {
		if group, err := op.GroupGetEnabledMap(requestModel, ctx); err == nil {
			scope := wsAffinityScope{APIKeyID: apiKeyID, GroupID: group.ID, RequestModel: requestModel, ResponseID: requestedPreviousResponseID}
			if entry, ok := getWSAffinityStore().Get(ctx, scope); ok {
				preferredSticky = &balancer.SessionEntry{ChannelID: entry.ChannelID, ChannelKeyID: entry.ChannelKeyID, Timestamp: time.Now()}
				log.Debugf("ws response affinity hit (apikey=%d, group=%d, request_model=%s, previous_response_id=%s, channel=%d, key=%d)",
					apiKeyID, group.ID, requestModel, requestedPreviousResponseID, entry.ChannelID, entry.ChannelKeyID)
			}
		}
	}

	prewarm := string(reqBody["generate"]) == "false"
	delete(reqBody, "generate")

	// Force stream mode
	reqBody["stream"] = json.RawMessage("true")

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		writeWSError(ctx, conn, 500, "server_error", "Failed to build request")
		return conversationState
	}

	// Parse request
	inAdapter := inbound.Get(inbound.InboundTypeOpenAIResponse)
	internalRequest, err := inAdapter.TransformRequest(ctx, bodyBytes)
	if err != nil {
		writeWSError(ctx, conn, 400, "invalid_request", err.Error())
		return conversationState
	}
	internalRequest.RawHeaders = headers.Clone()
	originalRequest := cloneInternalRequest(internalRequest)
	continuationRequested := allowStoredRestore || requestContainsToolOutputs(originalRequest)
	if !continuationRequested {
		deleteWSConversationState(apiKeyID, requestModel, downstreamSessionID)
		conversationState = nil
		preferredSticky = nil
	}
	executionRequest := originalRequest
	if conversationState != nil && continuationRequested {
		if conversationState.ShouldUseNativeContinuation(originalRequest) {
			log.Debugf("ws relay using native continuation (apikey=%d, request_model=%s, previous_response_id=%s)", apiKeyID, requestModel, currentPreviousResponseID(originalRequest))
		} else if conversationState.ShouldUseLocalReplay(originalRequest) {
			replayedRequest := conversationState.BuildReplayRequest(originalRequest)
			if replayedRequest != nil {
				executionRequest = replayedRequest
			}
		}
	}

	// Check supported models
	if supportedModels != "" {
		supportedModelsArray := strings.Split(supportedModels, ",")
		found := false
		for _, m := range supportedModelsArray {
			if strings.TrimSpace(m) == executionRequest.Model {
				found = true
				break
			}
		}
		if !found {
			writeWSError(ctx, conn, 400, "invalid_request", "model not supported")
			return conversationState
		}
	}

	requestModel = executionRequest.Model
	if prewarm {
		return acknowledgeWSPrewarm(ctx, conn, originalRequest, downstreamSessionID, conversationState)
	}
	req, group, err := newWSRelayRequest(ctx, conn, inAdapter, apiKeyID, requestModel, cloneInternalRequest(executionRequest), originalRequest, preferredSticky, bodyBytes)
	if err != nil {
		status := 404
		code := "model_not_found"
		if err.Error() == "no available channel" {
			status = 503
			code = "no_available_channel"
		}
		writeWSError(ctx, conn, status, code, err.Error())
		return conversationState
	}
	turnCtx, logID, liveChars, endLog := trackRelay(ctx, apiKeyID, requestModel, req.metrics.StartTime, req.iter)
	defer endLog()
	req.ctx = turnCtx
	req.metrics.logID, req.metrics.liveChars = logID, liveChars
	req.wsSessionID, req.wsClientHeaders, req.wsReplayState = downstreamSessionID, headers, conversationState
	if executionRequest.IsOpenAIExactReplayRequest() {
		req.metrics.SetWSMode(dbmodel.RelayLogWSModeReplay)
	}

	autoRestart := conversationState != nil && continuationRequested && conversationState.CanAutoRestart(originalRequest)
	failedPreviousResponseID := currentPreviousResponseID(originalRequest)
	log.Debugf("ws relay prepared (apikey=%d, request_model=%s, previous_response_id=%s, auto_replay=%t, preferred_channel=%d, preferred_key=%d)",
		apiKeyID, requestModel, failedPreviousResponseID, autoRestart,
		func() int {
			if preferredSticky == nil {
				return 0
			}
			return preferredSticky.ChannelID
		}(),
		func() int {
			if preferredSticky == nil {
				return 0
			}
			return preferredSticky.ChannelKeyID
		}())
	result := runWSRelay(turnCtx, req, group)
	if result.ResetConversation && autoRestart && !req.streamWriter.Written() {
		log.Debugf("ws relay switching to replay (apikey=%d, request_model=%s, failed_previous_response_id=%s, reset_conversation=%t)",
			apiKeyID, requestModel, failedPreviousResponseID, result.ResetConversation)
		balancer.DeleteSticky(apiKeyID, requestModel)
		replayedRequest := conversationState.BuildReplayRequest(originalRequest)
		replayAdapter := inbound.Get(inbound.InboundTypeOpenAIResponse)
		replayReq, replayGroup, replayErr := newWSRelayRequest(turnCtx, conn, replayAdapter, apiKeyID, requestModel, replayedRequest, originalRequest, preferredSticky, bodyBytes)
		if replayErr == nil {
			replayReq.wsSessionID, replayReq.wsClientHeaders, replayReq.wsReplayState = downstreamSessionID, headers, conversationState
			replayReq.metrics.SetWSMode(dbmodel.RelayLogWSModeReplay)
			replayReq.metrics.SetWSRecovery(dbmodel.RelayLogWSRecoveryReplay)
			replayReq.metrics.logID, replayReq.metrics.liveChars = logID, liveChars
			replayReq.metrics.StartTime = req.metrics.StartTime
			replayReq.iter.ContinueAttempts(req.iter)
			bindRelayProgress(logID, replayReq.iter)
			req = replayReq
			group = replayGroup
			result = runWSRelay(turnCtx, req, group)
		}
	}

	result = finalizeWSRelay(ctx, conn, req, result)
	if result.Success {
		if conversationState == nil {
			conversationState = &wsConversationState{DownstreamSessionID: downstreamSessionID}
		}
		conversationState.DownstreamSessionID = downstreamSessionID
		if channelID, keyID := finalChannelKey(req.iter.Attempts()); channelID > 0 {
			conversationState.ChannelID = channelID
			conversationState.ChannelKeyID = keyID
		}
		if req.metrics.WSMode != nil && *req.metrics.WSMode == dbmodel.RelayLogWSModeReplay {
			conversationState.RememberReplayAlias(failedPreviousResponseID)
			conversationState.MarkReplayRecovered(originalRequest)
		} else {
			conversationState.MarkNativeContinuationReady()
		}
		conversationState.ApplySuccessfulTurn(originalRequest, req.metrics.InternalResponse)
		storeWSConversationState(apiKeyID, requestModel, conversationState, wsConversationStateTTL(group.SessionKeepTime))
		storeResponsesReplayState(apiKeyID, group.ID, requestModel, conversationState, wsConversationStateTTL(group.SessionKeepTime))
		log.Debugf("ws relay success state stored (apikey=%d, request_model=%s, ws_mode=%v, ws_recovery=%v, last_response_id=%s, channel=%d, key=%d)",
			apiKeyID, requestModel, req.metrics.WSMode, req.metrics.WSRecovery,
			strings.TrimSpace(conversationState.LastResponseID), conversationState.ChannelID, conversationState.ChannelKeyID)
		return conversationState
	}
	if result.ResetConversation {
		log.Debugf("ws relay clearing conversation state (apikey=%d, request_model=%s, err=%v)", apiKeyID, requestModel, result.Err)
		if conversationState != nil && conversationState.MatchesPreviousResponseID(failedPreviousResponseID) {
			deleteWSConversationState(apiKeyID, requestModel, downstreamSessionID)
			return nil
		}
		return conversationState
	}

	return conversationState
}

func acknowledgeWSPrewarm(ctx context.Context, conn *websocket.Conn, req *transformerModel.InternalLLMRequest, sessionID string, state *wsConversationState) *wsConversationState {
	if _, err := op.GroupGetEnabledMap(req.Model, ctx); err != nil {
		writeWSError(ctx, conn, http.StatusNotFound, "model_not_found", "model not found")
		return state
	}
	if conversation := req.GetOpenAIResponsesOptions().Conversation; len(conversation) > 0 && string(conversation) != "null" {
		writeWSError(ctx, conn, http.StatusBadRequest, "invalid_request", "generate:false is not supported with conversation")
		return state
	}
	if req.OpenAIPreviousResponseID() != "" && !state.ShouldUseLocalReplay(req) {
		writeWSError(ctx, conn, http.StatusConflict, "previous_response_not_found", "Previous response not found")
		return state
	}

	id := "resp_" + nextWSConnID()
	response := map[string]any{
		"id": id, "object": "response", "created_at": time.Now().Unix(),
		"model": req.Model, "status": "in_progress", "output": []any{},
	}
	if err := writeWSEvent(ctx, conn, map[string]any{"type": "response.created", "sequence_number": 0, "response": response}); err != nil {
		return state
	}
	response["status"] = "completed"
	response["usage"] = map[string]int{"input_tokens": 0, "output_tokens": 0, "total_tokens": 0}
	if err := writeWSEvent(ctx, conn, map[string]any{"type": "response.completed", "sequence_number": 1, "response": response}); err != nil {
		return state
	}
	if state == nil {
		state = &wsConversationState{DownstreamSessionID: sessionID}
	}
	state.ApplySuccessfulTurn(req, &transformerModel.InternalLLMResponse{ID: id})
	return state
}

func extractWSRequestModel(reqBody map[string]json.RawMessage) string {
	if len(reqBody) == 0 {
		return ""
	}
	modelRaw, ok := reqBody["model"]
	if !ok {
		return ""
	}
	var requestModel string
	if err := json.Unmarshal(modelRaw, &requestModel); err != nil {
		return ""
	}
	return requestModel
}

func newWSRelayRequest(
	ctx context.Context,
	conn *websocket.Conn,
	inAdapter transformerModel.Inbound,
	apiKeyID int,
	requestModel string,
	executionRequest *transformerModel.InternalLLMRequest,
	metricsRequest *transformerModel.InternalLLMRequest,
	preferredSticky *balancer.SessionEntry,
	rawBody []byte,
) (*relayRequest, *dbmodel.Group, error) {
	group, err := op.GroupGetEnabledMap(requestModel, ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("model not found")
	}

	iter := balancer.NewIteratorWithPreference(group, apiKeyID, requestModel, preferredSticky)
	if iter.Len() == 0 {
		return nil, nil, fmt.Errorf("no available channel")
	}

	return &relayRequest{
		c:                  nil,
		ctx:                ctx,
		inAdapter:          inAdapter,
		internalRequest:    executionRequest,
		metrics:            NewRelayMetrics(apiKeyID, requestModel, rawBody, metricsRequest),
		apiKeyID:           apiKeyID,
		requestModel:       requestModel,
		groupID:            group.ID,
		groupSessionTTL:    group.SessionKeepTime,
		groupParamOverride: group.ParamOverride,
		iter:               iter,
		rawBody:            rawBody,
		streamWriter:       NewWSStreamWriter(ctx, conn),
	}, &group, nil
}

func runWSRelay(ctx context.Context, req *relayRequest, group *dbmodel.Group) wsRelayResult {
	replayExact := req != nil && req.internalRequest != nil && req.internalRequest.IsOpenAIExactReplayRequest()
	maxSameChannelRetries := 1
	if group.RetryEnabled {
		maxSameChannelRetries = group.MaxRetries
		if maxSameChannelRetries <= 0 {
			maxSameChannelRetries = 3
		}
	}

	var toolErr error
	var compatibleChannel bool
	var lastErr error
	var lastResult attemptResult
	maxChannelAttempts := req.iter.Len()
	if replayExact && maxChannelAttempts > 3 {
		maxChannelAttempts = 3
	}

	for req.iter.Next() {
		if req.iter.Index() >= maxChannelAttempts {
			break
		}
		select {
		case <-ctx.Done():
			return wsRelayResult{Canceled: true, Err: ctx.Err()}
		default:
		}

		item := req.iter.Item()

		channel, err := op.ChannelGet(item.ChannelID, ctx)
		if err != nil {
			req.iter.Skip(item.ChannelID, 0, fmt.Sprintf("channel_%d", item.ChannelID), fmt.Sprintf("channel not found: %v", err))
			lastErr = err
			continue
		}
		if !channel.Enabled {
			req.iter.Skip(channel.ID, 0, channel.Name, "channel disabled")
			continue
		}
		configuredChannel := channel
		resolution := channelroute.Resolve(*configuredChannel, item.ModelName, req.internalRequest.RawAPIFormat)
		effectiveChannel := *configuredChannel
		effectiveChannel.Type = resolution.Type
		channel = &effectiveChannel

		outAdapter := outbound.Get(channel.Type)
		if outAdapter == nil {
			req.iter.Skip(channel.ID, 0, channel.Name, fmt.Sprintf("unsupported channel type: %d", channel.Type))
			continue
		}

		if !outbound.IsChatChannelType(channel.Type) {
			req.iter.Skip(channel.ID, 0, channel.Name, "channel type not compatible with chat request")
			continue
		}

		if err := channel.Type.ValidateTools(req.internalRequest); err != nil {
			toolErr = err
			req.iter.Skip(channel.ID, 0, channel.Name, err.Error())
			continue
		}
		compatibleChannel = true

		req.internalRequest.Model = item.ModelName

		selectOpts := dbmodel.ChannelKeySelectOptions{
			ExcludeKeyIDs:  make(map[int]struct{}),
			PreferredKeyID: req.iter.StickyKeyID(),
		}

		var usedKey dbmodel.ChannelKey
		for {
			usedKey = req.iter.SelectChannelKey(channel, selectOpts)
			if usedKey.ChannelKey == "" {
				break
			}
			if !req.iter.SkipCircuitBreak(channel.ID, usedKey.ID, channel.Name) {
				break
			}
			selectOpts.ExcludeKeyIDs[usedKey.ID] = struct{}{}
			usedKey = dbmodel.ChannelKey{}
		}
		if usedKey.ChannelKey == "" {
			if len(selectOpts.ExcludeKeyIDs) == 0 {
				req.iter.Skip(channel.ID, 0, channel.Name, "no available key")
			}
			continue
		}

		log.Debugf("ws request model %s, forwarding to channel: %s model: %s route=%d source=%s (attempt %d/%d)",
			req.requestModel, channel.Name, item.ModelName, resolution.Type, resolution.Source, req.iter.Index()+1, req.iter.Len())

		var result attemptResult
		protocolFallbackUsed := false
		for retryNum := 0; retryNum < maxSameChannelRetries; retryNum++ {
			if retryNum > 0 {
				delay := computeBackoff(retryNum, result.RetryAfter)
				select {
				case <-ctx.Done():
					return wsRelayResult{Canceled: true, Err: ctx.Err()}
				case <-time.After(delay):
				}
			}

			ra := &relayAttempt{
				relayRequest:         req,
				outAdapter:           outAdapter,
				channel:              channel,
				usedKey:              usedKey,
				firstTokenTimeOutSec: group.FirstTokenTimeOut,
			}

			result = ra.attempt()
			if !protocolFallbackUsed && !replayExact &&
				configuredChannel.Type == outbound.OutboundTypeAuto &&
				resolution.Source != channelroute.SourceOverride &&
				resolution.Source != channelroute.SourceRequired &&
				!result.Success && !result.Written && !result.Canceled && !result.ResetConversation && !result.FirstTokenTimeout {
				suggested, mismatch := detectProtocolFallback(result.StatusCode, inbound.InboundTypeOpenAIResponse, result.Err)
				if mismatch {
					if fallbackType, ok := channelroute.Fallback(*configuredChannel, channel.Type, suggested); ok {
						fallbackChannel := *configuredChannel
						fallbackChannel.Type = fallbackType
						fallbackAdapter := outbound.Get(fallbackType)
						if fallbackAdapter != nil && fallbackType.ValidateTools(req.internalRequest) == nil && outbound.IsChatChannelType(fallbackType) {
							protocolFallbackUsed = true
							fallbackAttempt := &relayAttempt{
								relayRequest:         req,
								outAdapter:           fallbackAdapter,
								channel:              &fallbackChannel,
								usedKey:              usedKey,
								firstTokenTimeOutSec: group.FirstTokenTimeOut,
							}
							log.Infof("auto ws route fallback channel=%d model=%s from=%d to=%d status=%d", configuredChannel.ID, item.ModelName, channel.Type, fallbackType, result.StatusCode)
							result = fallbackAttempt.attempt()
							if result.Success {
								if err := op.ChannelModelRouteLearn(configuredChannel.ID, item.ModelName, fallbackType, ctx); err != nil {
									log.Warnf("failed to persist auto ws route channel=%d model=%s: %v", configuredChannel.ID, item.ModelName, err)
								}
								channel = &fallbackChannel
								outAdapter = fallbackAdapter
							}
						}
					}
				}
			}
			if result.Success || result.Written || result.Canceled || result.ResetConversation || result.FirstTokenTimeout || req.iter.HasSiteBackup() || !isRetryableStatus(result.StatusCode) {
				break
			}
		}

		if !result.Success && !result.Written && !result.Canceled && !result.ResetConversation {
			failureKind := circuitFailureKind(group.RetryEnabled && !req.iter.HasSiteBackup(), result.StatusCode)
			if replayExact && result.StatusCode == http.StatusServiceUnavailable && isNoAvailableAccountError(relayErrorMessage(result.Err)) {
				failureKind = balancer.FailureHard
			}
			balancer.RecordFailure(channel.ID, usedKey.ID, req.internalRequest.Model, failureKind)
		}

		if result.Success {
			var respID string
			if req.metrics.InternalResponse != nil {
				respID = req.metrics.InternalResponse.ID
			}
			return wsRelayResult{Success: true, ResponseID: respID}
		}
		if result.ResetConversation {
			if publicErr, ok := classifyWSPublicError(result.Err, result.StatusCode); ok {
				return wsRelayResult{ResetConversation: publicErr.ResetConversation, Err: result.Err, PublicError: &publicErr}
			}
			return wsRelayResult{ResetConversation: true, Err: result.Err}
		}
		if result.Canceled || result.Written {
			return wsRelayResult{Written: result.Written, Canceled: result.Canceled, Err: result.Err}
		}
		lastErr = result.Err
		lastResult = result
	}

	if toolErr != nil && !compatibleChannel {
		return wsRelayResult{Err: toolErr, PublicError: &wsPublicError{Status: http.StatusBadRequest, Code: "unsupported_tool", Message: toolErr.Error()}}
	}
	if publicErr, ok := classifyWSPublicError(lastErr, lastResult.StatusCode); ok {
		return wsRelayResult{ResetConversation: publicErr.ResetConversation, Err: lastErr, PublicError: &publicErr}
	}
	return wsRelayResult{Err: lastErr}
}

func finalizeWSRelay(ctx context.Context, conn *websocket.Conn, req *relayRequest, result wsRelayResult) wsRelayResult {
	if result.Success {
		req.metrics.SaveWithChannelStats(ctx, true, nil, req.iter.Attempts(), false)
		return result
	}

	req.metrics.SaveWithChannelStats(req.ctx, false, result.Err, req.iter.Attempts(), false)
	if errors.Is(context.Cause(req.ctx), op.ErrRelayCanceledByAdmin) {
		writeWSError(ctx, conn, 499, "relay.request_canceled", op.ErrRelayCanceledByAdmin.Error())
		return result
	}
	if result.Canceled {
		return result
	}
	if writer, ok := req.streamWriter.(*WSStreamWriter); ok && writer.terminalWritten() {
		return result
	}
	if result.PublicError != nil {
		if result.PublicError.ResetConversation {
			balancer.DeleteSticky(req.apiKeyID, req.requestModel)
			if previous := currentPreviousResponseID(req.internalRequest); previous != "" {
				writeWSError(ctx, conn, http.StatusConflict, "previous_response_not_found", "Previous response not found")
				return result
			}
		}
		writeWSError(ctx, conn, result.PublicError.Status, result.PublicError.Code, result.PublicError.Message)
		return result
	}
	if result.Written {
		writeWSError(ctx, conn, http.StatusBadGateway, "upstream_stream_error", "Upstream stream disconnected before completion")
	} else {
		writeWSError(ctx, conn, http.StatusBadGateway, "all_channels_failed", "All channels failed")
	}
	return result
}

func rewriteWSPreviousResponseID(reqBody map[string]json.RawMessage, state *wsConversationState) {
	if state == nil || len(reqBody) == 0 {
		return
	}
	raw, ok := reqBody["previous_response_id"]
	if !ok || len(raw) == 0 {
		return
	}
	var previousResponseID string
	if err := json.Unmarshal(raw, &previousResponseID); err != nil {
		return
	}
	if !state.ShouldRewritePreviousResponseID(previousResponseID) {
		return
	}
	reqBody["previous_response_id"] = json.RawMessage(fmt.Sprintf("%q", state.LastResponseID))
}

func currentPreviousResponseID(req *transformerModel.InternalLLMRequest) string {
	return req.OpenAIPreviousResponseID()
}

func wsRequestExplicitlyRequestsContinuation(reqBody map[string]json.RawMessage) bool {
	if len(reqBody) == 0 {
		return false
	}
	if raw, ok := reqBody["previous_response_id"]; ok && len(raw) > 0 {
		var previousResponseID string
		if err := json.Unmarshal(raw, &previousResponseID); err == nil && strings.TrimSpace(previousResponseID) != "" {
			return true
		}
	}
	if raw, ok := reqBody["conversation"]; ok && len(raw) > 0 && string(raw) != "null" {
		return true
	}
	return false
}

func writeWSError(ctx context.Context, conn *websocket.Conn, status int, code, message string) {
	if err := writeWSEvent(ctx, conn, wsErrorEvent(status, code, message)); err != nil {
		log.Debugf("ws error event write failed: %v", err)
	}
}

func wsErrorEvent(status int, code, message string) map[string]any {
	errorType := "invalid_request_error"
	switch {
	case status == http.StatusUnauthorized:
		errorType = "authentication_error"
	case status == http.StatusTooManyRequests:
		errorType = "rate_limit_error"
	case status >= http.StatusInternalServerError:
		errorType = "server_error"
	}
	return map[string]any{
		"type":   "error",
		"status": status,
		"error": map[string]interface{}{
			"type":    errorType,
			"code":    code,
			"message": message,
		},
	}
}

func finalChannelKey(attempts []dbmodel.ChannelAttempt) (int, int) {
	var lastChannelID int
	var lastChannelKeyID int
	for i := len(attempts) - 1; i >= 0; i-- {
		attempt := attempts[i]
		if attempt.Status == dbmodel.AttemptSuccess {
			return attempt.ChannelID, attempt.ChannelKeyID
		}
		if attempt.Status == dbmodel.AttemptFailed && lastChannelID == 0 {
			lastChannelID = attempt.ChannelID
			lastChannelKeyID = attempt.ChannelKeyID
		}
	}
	return lastChannelID, lastChannelKeyID
}
