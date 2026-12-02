package relay

import (
	"context"
	"strings"

	dbmodel "github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/utils/log"
)

func (ra *relayAttempt) recordSuccessfulWSAffinity(pc *pooledConn) {
	if ra == nil || ra.metrics == nil || ra.metrics.InternalResponse == nil || pc == nil {
		return
	}
	responseID := strings.TrimSpace(ra.metrics.InternalResponse.ID)
	pc.lastResponseID = responseID
	if responseID == "" {
		return
	}
	ttl := wsAffinityTTL(ra.groupSessionTTL)
	bindWSResponseConn(responseID, pc.id, ttl)
	if ra.apiKeyID <= 0 || ra.groupID <= 0 || strings.TrimSpace(ra.requestModel) == "" {
		return
	}
	scope := wsAffinityScope{
		APIKeyID:     ra.apiKeyID,
		GroupID:      ra.groupID,
		RequestModel: ra.requestModel,
		ResponseID:   responseID,
	}
	entry := wsAffinityEntry{
		ChannelID:     ra.channel.ID,
		ChannelKeyID:  ra.usedKey.ID,
		UpstreamModel: ra.internalRequest.Model,
	}
	ctx := ra.requestContext()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := getWSAffinityStore().Set(ctx, scope, entry, ttl); err != nil {
		log.Debugf("failed to persist ws response affinity (apikey=%d, group=%d, request_model=%s, response_id=%s): %v", ra.apiKeyID, ra.groupID, ra.requestModel, responseID, err)
	}
}

func (ra *relayAttempt) acquireUpstreamWS(ctx context.Context, redial bool) *pooledConn {
	previous := currentPreviousResponseID(ra.internalRequest)
	preferred, _ := getWSResponseConn(previous)
	pc := tryUpstreamWS(ctx, ra.channel, ra.channel.GetBaseUrl(), ra.usedKey.ChannelKey, ra.usedKey.ID,
		ra.clientRequestHeaders(), preferred, ra.wsSessionID, redial)
	if pc != nil && ra.wsSessionID != "" && previous != "" && previous != pc.lastResponseID {
		ra.prepareKnownWSReplay()
	}
	return pc
}

func (ra *relayAttempt) prepareKnownWSReplay() bool {
	if currentPreviousResponseID(ra.internalRequest) == "" || !ra.wsReplayState.ShouldUseLocalReplay(ra.internalRequest) {
		return false
	}
	replay := ra.wsReplayState.BuildReplayRequest(ra.internalRequest)
	if replay == nil {
		return false
	}
	ra.internalRequest = replay
	ra.metrics.SetWSMode(dbmodel.RelayLogWSModeReplay)
	ra.metrics.SetWSRecovery(dbmodel.RelayLogWSRecoveryReplay)
	return true
}
