package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const (
	sseClientBufferSize = 32
	sseMaxClients       = 512
	sseHeartbeatPeriod  = 25 * time.Second
)

// SSEEvent represents a real-time browser notification pushed over /api/v1/events.
type SSEEvent struct {
	Type      string    `json:"type"`
	Payload   any       `json:"payload,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// SSEHub is a bounded, non-blocking per-client Server-Sent Events broadcaster.
// Slow consumers drop events rather than blocking writers.
type SSEHub struct {
	mu      sync.Mutex
	clients map[chan SSEEvent]struct{}
	closed  bool
}

// NewSSEHub constructs an [SSEHub].
func NewSSEHub() *SSEHub {
	return &SSEHub{
		clients: make(map[chan SSEEvent]struct{}),
	}
}

// Subscribe registers a new bounded client channel, returning false if at capacity or closed.
func (h *SSEHub) Subscribe() (chan SSEEvent, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || len(h.clients) >= sseMaxClients {
		return nil, false
	}
	ch := make(chan SSEEvent, sseClientBufferSize)
	h.clients[ch] = struct{}{}
	return ch, true
}

// Unsubscribe removes and closes ch.
func (h *SSEHub) Unsubscribe(ch chan SSEEvent) {
	h.mu.Lock()
	if _, ok := h.clients[ch]; ok {
		delete(h.clients, ch)
		close(ch)
	}
	h.mu.Unlock()
}

// Broadcast sends ev to all connected clients without blocking slow consumers.
func (h *SSEHub) Broadcast(ev SSEEvent) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.clients {
		select {
		case ch <- ev:
		default:
			// Drop event for slow client so producers never block.
		}
	}
}

// Close disconnects all active SSE clients cleanly during graceful shutdown.
func (h *SSEHub) Close() {
	h.mu.Lock()
	h.closed = true
	for ch := range h.clients {
		delete(h.clients, ch)
		close(ch)
	}
	h.mu.Unlock()
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	ch, ok := s.sse.Subscribe()
	if !ok {
		writeJSONError(w, http.StatusServiceUnavailable, "too many live event streams")
		return
	}
	defer s.sse.Unsubscribe(ch)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ticker := time.NewTicker(sseHeartbeatPeriod)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			data, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, string(data))
			flusher.Flush()
		}
	}
}
