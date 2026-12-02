package relay

import (
	"context"
	"fmt"
	"testing"
)

func TestIsClientCancellationMatchesWrappedRequestErrors(t *testing.T) {
	ctx := context.Background()

	if !isClientCancellation(ctx, fmt.Errorf("failed to send request: %w", context.Canceled)) {
		t.Fatalf("expected wrapped context.Canceled to be treated as client cancellation")
	}
	upstreamTimeout := fmt.Errorf("failed to send request: %w", context.DeadlineExceeded)
	if isClientCancellation(ctx, upstreamTimeout) {
		t.Fatal("an upstream timeout with a live request context should allow failover")
	}
	expired, cancel := context.WithTimeout(ctx, 0)
	defer cancel()
	if !isClientCancellation(expired, upstreamTimeout) {
		t.Fatal("an expired request context should stop failover")
	}
}

func TestIsClientCancellationFallsBackToContextState(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if !isClientCancellation(ctx, fmt.Errorf("upstream request aborted")) {
		t.Fatalf("expected canceled request context to be treated as client cancellation")
	}
}

func TestIsClientCancellationIgnoresOrdinaryErrors(t *testing.T) {
	if isClientCancellation(context.Background(), fmt.Errorf("dial tcp timeout")) {
		t.Fatalf("expected ordinary upstream error to not be treated as client cancellation")
	}
}

func TestIsClientCancellationIgnoresFirstTokenTimeout(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errFirstTokenTimeout)
	if isClientCancellation(ctx, contextError(ctx)) {
		t.Fatal("a first-token timeout should allow a retry on another channel")
	}
}
