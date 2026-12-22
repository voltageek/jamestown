package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// ActiveSession represents a live browser session currently running diagnostics.
type ActiveSession struct {
	ID        string    `json:"id"`
	Site      string    `json:"site"`
	IP        string    `json:"ip"`
	Stage     string    `json:"stage"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Hub manages live Server-Sent Events subscribers and active test session tracking.
type Hub struct {
	mu       sync.RWMutex
	subs     map[chan []byte]struct{}
	sessions map[string]ActiveSession
}

// NewHub creates a live event hub.
func NewHub() *Hub {
	return &Hub{
		subs:     make(map[chan []byte]struct{}),
		sessions: make(map[string]ActiveSession),
	}
}

// UpdateSession upserts an active client test session and broadcasts the change.
func (h *Hub) UpdateSession(id, site, ip, stage string) {
	h.mu.Lock()
	h.sessions[id] = ActiveSession{
		ID:        id,
		Site:      site,
		IP:        ip,
		Stage:     stage,
		UpdatedAt: time.Now(),
	}
	list := h.sessionsLocked()
	h.mu.Unlock()

	h.Broadcast("sessions", list)
}

// RemoveSession removes a completed or disconnected client session.
func (h *Hub) RemoveSession(id string) {
	h.mu.Lock()
	_, existed := h.sessions[id]
	delete(h.sessions, id)
	list := h.sessionsLocked()
	h.mu.Unlock()

	if existed {
		h.Broadcast("sessions", list)
	}
}

// Sessions returns a snapshot of currently active client test sessions (pruning stale >3m entries).
func (h *Hub) Sessions() []ActiveSession {
	h.mu.Lock()
	defer h.mu.Unlock()
	cutoff := time.Now().Add(-3 * time.Minute)
	for k, v := range h.sessions {
		if v.UpdatedAt.Before(cutoff) {
			delete(h.sessions, k)
		}
	}
	return h.sessionsLocked()
}

func (h *Hub) sessionsLocked() []ActiveSession {
	out := make([]ActiveSession, 0, len(h.sessions))
	for _, v := range h.sessions {
		out = append(out, v)
	}
	return out
}

// Broadcast sends a named SSE JSON event to all connected dashboard tabs.
func (h *Hub) Broadcast(event string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	msg := []byte(fmt.Sprintf("event: %s\ndata: %s\n\n", event, raw))

	h.mu.RLock()
	defer h.mu.RUnlock()
	for ch := range h.subs {
		select {
		case ch <- msg:
		default:
			// Drop if subscriber buffer is full so slow clients never stall server.
		}
	}
}

// ServeHTTP streams Server-Sent Events to /results dashboard clients.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := make(chan []byte, 32)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}()

	_, _ = w.Write([]byte(": connected\n\n"))
	flusher.Flush()

	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			if _, err := w.Write(msg); err != nil {
				return
			}
			flusher.Flush()
		case <-keepalive.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
