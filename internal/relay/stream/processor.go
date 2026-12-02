package stream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/bestruirui/octopus/internal/utils/log"
	"github.com/bestruirui/octopus/internal/utils/safe"
	"github.com/looplj/axonhub/llm"
	"github.com/tmaxmax/go-sse"
)

// ErrEmptyUpstreamStream marks 200 SSE streams that ended without forwarding
// any payload (all events skipped by transform or no events at all).
// Relay should fail over to another channel.
var ErrEmptyUpstreamStream = errors.New("upstream stream ended without forwarding any payload")

// Share the transformer error so callers can classify premature EOF with errors.Is.
var ErrIncompleteUpstreamStream = llm.ErrStreamIncomplete

var ErrUpstreamStreamRead = errors.New("stream read error")

// StreamSource abstracts different event sources (SSE, WebSocket, raw bytes).
type StreamSource interface {
	// ReadEvent blocks until the next event is available or returns an error.
	// Returns io.EOF when the stream ends normally.
	ReadEvent(ctx context.Context) ([]byte, error)

	// Close releases resources. Must be idempotent.
	Close() error
}

// StreamTransform converts raw event data to the client's expected format.
// Returns nil/empty slice to skip writing (e.g., keep-alive events).
// A nonempty output with an error is a terminal error event: deliver it if
// a previous payload committed the response, then return the error.
// For passthrough, set to nil in StreamConfig.
type StreamTransform func(ctx context.Context, data []byte) ([]byte, error)

// StreamWriter abstracts the HTTP/WebSocket response writer.
type StreamWriter interface {
	Write(data []byte) (int, error)
	Flush()
	Written() bool
	Header() http.Header
	WriteHeader(code int)
}

// StreamConfig configures a StreamProcessor instance.
type StreamConfig struct {
	// Core dependencies
	Source    StreamSource
	Transform StreamTransform // nil for passthrough
	Writer    StreamWriter
	Context   context.Context

	// Timeout & heartbeat
	FirstTokenTimeout time.Duration // 0 to disable
	HeartbeatInterval time.Duration // 0 to disable

	// Callbacks
	OnFirstToken func()                                            // Called when first payload written
	OnFinish     func(ctx context.Context, rawStream []byte) error // Called on stream end
	// Complete checks protocol completion for converted streams without buffering
	// their contents. A transport EOF alone does not imply a complete response.
	Complete func() bool

	// InspectStart checks buffered SSE until the first output is ready to
	// forward. An error before that point lets the relay try another channel.
	InspectStart func(output []byte, atEOF bool) (ready bool, err error)

	// Passthrough-specific
	BufferRawStream bool                // Enable raw stream buffering for metrics
	TerminalEvents  map[string]struct{} // Protocol terminal events for early completion
}

// StreamProcessor unifies all stream handling logic.
type StreamProcessor struct {
	config StreamConfig

	// State
	rawBuffer      bytes.Buffer
	startBuffer    bytes.Buffer
	payloadWritten bool
	firstToken     bool
}

// NewStreamProcessor creates a processor from config.
func NewStreamProcessor(config StreamConfig) *StreamProcessor {
	return &StreamProcessor{
		config:     config,
		firstToken: true,
	}
}

// Run executes the unified stream processing loop.
func (p *StreamProcessor) Run() error {
	// Set SSE response headers
	headers := p.config.Writer.Header()
	headers.Set("Content-Type", "text/event-stream")
	headers.Set("Cache-Control", "no-cache")
	headers.Set("Connection", "keep-alive")
	headers.Set("X-Accel-Buffering", "no")

	// Setup heartbeat ticker
	var heartbeatTicker *time.Ticker
	var heartbeatC <-chan time.Time
	if p.config.HeartbeatInterval > 0 {
		heartbeatTicker = time.NewTicker(p.config.HeartbeatInterval)
		heartbeatC = heartbeatTicker.C
		defer heartbeatTicker.Stop()
	}

	// Setup first token timeout
	var firstTokenTimer *time.Timer
	var firstTokenC <-chan time.Time
	if p.firstToken && p.config.FirstTokenTimeout > 0 {
		firstTokenTimer = time.NewTimer(p.config.FirstTokenTimeout)
		firstTokenC = firstTokenTimer.C
		defer func() {
			if firstTokenTimer != nil {
				firstTokenTimer.Stop()
			}
		}()
	}

	// Async read from source — use a derived context so we can unblock on any exit.
	readCtx, readCancel := context.WithCancel(p.config.Context)
	defer readCancel()
	defer p.config.Source.Close()

	type readResult struct {
		data []byte
		err  error
	}
	results := make(chan readResult, 1)
	safe.Go("stream-processor-read", func() {
		defer close(results)
		for {
			data, err := p.config.Source.ReadEvent(readCtx)
			select {
			case results <- readResult{data: data, err: err}:
			case <-readCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	})

	// Main event loop
	for {
		select {
		case <-p.config.Context.Done():
			return p.handleDisconnect()

		case <-firstTokenC:
			return p.handleFirstTokenTimeout()

		case <-heartbeatC:
			if err := p.writeHeartbeat(); err != nil {
				return err
			}

		case r, ok := <-results:
			if !ok {
				// Channel closed, stream ended
				return p.finalize()
			}

			if r.err != nil {
				if r.err == io.EOF {
					return p.finalize()
				}
				if p.config.Context.Err() != nil {
					return p.handleDisconnect()
				}
				return fmt.Errorf("%w: %w", ErrUpstreamStreamRead, r.err)
			}

			if len(r.data) == 0 {
				continue
			}

			// Buffer raw data if enabled
			if p.config.BufferRawStream {
				p.rawBuffer.Write(r.data)
			}

			// Transform and write
			if err := p.processEvent(r.data); err != nil {
				return err
			}

			// First token handling
			if p.firstToken && p.payloadWritten {
				p.firstToken = false
				if p.config.OnFirstToken != nil {
					p.config.OnFirstToken()
				}
				if firstTokenTimer != nil {
					if !firstTokenTimer.Stop() {
						select {
						case <-firstTokenTimer.C:
						default:
						}
					}
					firstTokenTimer = nil
					firstTokenC = nil
				}
			}
		}
	}
}

// processEvent transforms and writes a single event.
func (p *StreamProcessor) processEvent(data []byte) error {
	var output []byte
	var err error

	if p.config.Transform != nil {
		output, err = p.config.Transform(p.config.Context, data)
		if err != nil && (len(output) == 0 || !p.payloadWritten) {
			return fmt.Errorf("transform error: %w", err)
		}
		if len(output) == 0 {
			return nil // Skip empty output
		}
	} else {
		output = data // Passthrough
	}

	if !p.payloadWritten && p.config.InspectStart != nil {
		p.startBuffer.Write(output)
		ready, inspectErr := p.config.InspectStart(p.startBuffer.Bytes(), false)
		if inspectErr != nil || !ready {
			return inspectErr
		}
		output = p.startBuffer.Bytes()
		p.startBuffer = bytes.Buffer{}
	}

	if writeErr := p.writePayload(output); writeErr != nil {
		return writeErr
	}
	if err != nil {
		return fmt.Errorf("transform error: %w", err)
	}
	return nil
}

func (p *StreamProcessor) writePayload(output []byte) error {
	written, err := p.config.Writer.Write(output)
	p.payloadWritten = p.payloadWritten || written > 0
	if err != nil {
		return fmt.Errorf("write error: %w", err)
	}
	p.config.Writer.Flush()
	return nil
}

// writeHeartbeat sends SSE heartbeat (comment line).
func (p *StreamProcessor) writeHeartbeat() error {
	if _, err := p.config.Writer.Write([]byte(":\n\n")); err != nil {
		return err
	}
	p.config.Writer.Flush()
	return nil
}

// handleDisconnect handles context cancellation or timeout.
func (p *StreamProcessor) handleDisconnect() error {
	// Check for terminal events in buffered stream
	if p.config.Complete != nil || (p.config.BufferRawStream && len(p.config.TerminalEvents) > 0) {
		if p.streamReachedTerminal() {
			log.Debugf("client disconnected but stream reached terminal event, treating as success")
			return p.finalize()
		}
	}

	err := p.config.Context.Err()
	log.Debugf("client disconnected, stopping stream: written=%t first_token_seen=%t err=%v",
		p.payloadWritten, !p.firstToken, err)

	if p.config.BufferRawStream && p.rawBuffer.Len() > 0 {
		// Still call OnFinish to collect partial metrics
		if p.config.OnFinish != nil {
			_ = p.config.OnFinish(context.Background(), p.rawBuffer.Bytes())
		}
	}

	return err
}

// handleFirstTokenTimeout returns first token timeout error.
func (p *StreamProcessor) handleFirstTokenTimeout() error {
	log.Warnf("first token timeout (%v), switching channel", p.config.FirstTokenTimeout)
	return fmt.Errorf("first token timeout after %v", p.config.FirstTokenTimeout)
}

// finalize completes the stream and calls OnFinish callback.
func (p *StreamProcessor) finalize() error {
	if !p.payloadWritten {
		if p.startBuffer.Len() == 0 {
			return ErrEmptyUpstreamStream
		}
		ready, err := p.config.InspectStart(p.startBuffer.Bytes(), true)
		if err != nil {
			return err
		}
		if !ready && (p.config.Complete == nil || !p.config.Complete()) {
			return ErrIncompleteUpstreamStream
		}
		if err := p.writePayload(p.startBuffer.Bytes()); err != nil {
			return err
		}
		if p.config.OnFirstToken != nil {
			p.config.OnFirstToken()
		}
	}

	log.Debugf("stream end (payload_written=%t)", p.payloadWritten)

	if p.config.OnFinish != nil {
		rawStream := p.rawBuffer.Bytes()
		if err := p.config.OnFinish(p.config.Context, rawStream); err != nil {
			return err
		}
	}
	if (p.config.Complete != nil || len(p.config.TerminalEvents) > 0) && !p.streamReachedTerminal() {
		return ErrIncompleteUpstreamStream
	}

	return nil
}

// PayloadWritten returns whether any payload has been written to the client.
func (p *StreamProcessor) PayloadWritten() bool {
	return p.payloadWritten
}

// streamReachedTerminal checks if buffered stream contains a terminal event.
func (p *StreamProcessor) streamReachedTerminal() bool {
	if p.config.Complete != nil {
		return p.config.Complete()
	}
	if p.rawBuffer.Len() == 0 {
		return false
	}

	readCfg := &sse.ReadConfig{MaxEventSize: 32 * 1024 * 1024}
	for ev, err := range sse.Read(bytes.NewReader(p.rawBuffer.Bytes()), readCfg) {
		if err != nil {
			break
		}

		// Extract event type
		typ := strings.TrimSpace(ev.Type)
		if typ == "" {
			data := ev.Data
			if len(data) > 0 && data[0] == '{' {
				typ = extractJSONType(data)
			}
		}

		if _, ok := p.config.TerminalEvents[typ]; ok {
			return true
		}
	}

	return false
}

// extractJSONType reads the top-level type, independent of property order.
// Nested output items and text containing "type" are not stream terminals.
func extractJSONType(data string) string {
	var event struct {
		Type string `json:"type"`
	}
	if json.Unmarshal([]byte(data), &event) == nil {
		return event.Type
	}
	return ""
}
