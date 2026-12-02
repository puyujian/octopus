package relay

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"sync"

	"github.com/coder/websocket"
)

// WSStreamWriter sends the JSON payloads from SSE as WebSocket text frames.
type WSStreamWriter struct {
	conn         *websocket.Conn
	ctx          context.Context
	written      bool
	terminal     bool
	pending      []byte
	rewriteFrame func([]byte) []byte
	mu           sync.Mutex
}

func NewWSStreamWriter(ctx context.Context, conn *websocket.Conn) *WSStreamWriter {
	return &WSStreamWriter{conn: conn, ctx: ctx}
}

func (w *WSStreamWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	// The HTTP fallback can split a JSON data line across several reads.
	lineEnd := bytes.LastIndexByte(data, '\n') + 1
	if lineEnd == 0 {
		if len(w.pending)+len(data) > maxSSEEventSize {
			return 0, fmt.Errorf("SSE line exceeds %d bytes", maxSSEEventSize)
		}
		w.pending = append(w.pending, data...)
		return len(data), nil
	}
	complete, remainder := data[:lineEnd], data[lineEnd:]
	if len(w.pending)+bytes.IndexByte(complete, '\n') > maxSSEEventSize || len(remainder) > maxSSEEventSize {
		return 0, fmt.Errorf("SSE line exceeds %d bytes", maxSSEEventSize)
	}
	if len(w.pending) > 0 {
		complete = append(w.pending, complete...)
	}
	defer func() { w.pending = append(w.pending[:0], remainder...) }()
	for line := range bytes.SplitSeq(complete, []byte("\n")) {
		if len(line) > maxSSEEventSize {
			return 0, fmt.Errorf("SSE line exceeds %d bytes", maxSSEEventSize)
		}
		frame, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:"))
		frame = bytes.TrimSpace(frame)
		if !ok || len(frame) == 0 || bytes.Equal(frame, []byte("[DONE]")) {
			continue
		}
		if err := w.writeFrameLocked(frame); err != nil {
			return 0, err
		}
	}
	return len(data), nil
}

func (w *WSStreamWriter) writeFrame(frame []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writeFrameLocked(frame)
}

func (w *WSStreamWriter) writeFrameLocked(frame []byte) error {
	if w.rewriteFrame != nil {
		frame = w.rewriteFrame(frame)
	}
	ctx, cancel := context.WithTimeout(w.ctx, wsWriteTimeout)
	defer cancel()
	if err := w.conn.Write(ctx, websocket.MessageText, frame); err != nil {
		return err
	}
	w.written = true
	w.terminal = w.terminal || isWSPassthroughTerminal(frame)
	return nil
}

func (w *WSStreamWriter) terminalWritten() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.terminal
}

func (w *WSStreamWriter) Flush() {}

func (w *WSStreamWriter) Written() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.written
}

func (w *WSStreamWriter) Header() http.Header { return http.Header{} }

func (w *WSStreamWriter) WriteHeader(code int) {}
