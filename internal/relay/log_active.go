package relay

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/relay/balancer"
	"github.com/bestruirui/octopus/internal/server/resp"
	"github.com/gin-gonic/gin"
)

func trackRelay(ctx context.Context, apiKeyID int, modelName string, start time.Time, iter *balancer.Iterator) (context.Context, int64, *atomic.Int64, func()) {
	key, _ := op.APIKeyGet(apiKeyID, ctx)
	ctx, id, chars, end := op.RelayLogBegin(ctx, model.RelayLog{
		Time:              start.Unix(),
		RequestModelName:  modelName,
		RequestAPIKeyName: key.Name,
	}, start)
	bindRelayProgress(id, iter)
	return ctx, id, chars, end
}

func bindRelayProgress(id int64, iter *balancer.Iterator) {
	iter.OnChange = func(attempts []model.ChannelAttempt) {
		op.RelayLogProgress(id, attempts)
	}
}

func trackHTTPRelay(c *gin.Context, apiKeyID int, modelName string, start time.Time, iter *balancer.Iterator, heartbeat *earlyHeartbeat) (context.Context, int64, *atomic.Int64, func()) {
	ctx, id, chars, end := trackRelay(c.Request.Context(), apiKeyID, modelName, start, iter)
	c.Request = c.Request.WithContext(ctx)
	return ctx, id, chars, func() {
		if errors.Is(context.Cause(ctx), op.ErrRelayCanceledByAdmin) {
			heartbeat.Stop()
			if heartbeat.HeaderWritten() || (heartbeat != nil && c.Writer.Written() && c.Writer.Header().Get("Content-Type") == "text/event-stream") {
				heartbeat.WriteSSEError(499, op.ErrRelayCanceledByAdmin.Error())
			} else if !c.Writer.Written() {
				resp.ErrorWithCode(c, 499, "relay.request_canceled", op.ErrRelayCanceledByAdmin.Error())
			}
		}
		end()
	}
}
