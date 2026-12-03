package handler

import "sync"

// ScanHub tracks live SSE connections from phone clients.
// It is keyed by scan session UUID string.
// Phone info (IP, user-agent) is stored in-memory alongside each channel.
type ScanHub struct {
	mu    sync.RWMutex
	conns map[string]*scanConn
}

type scanConn struct {
	ch        chan []byte
	ip        string
	userAgent string
}

// NewScanHub returns an initialised ScanHub.
func NewScanHub() *ScanHub {
	return &ScanHub{conns: make(map[string]*scanConn)}
}

// Register opens a channel for the given session and returns it together with
// a cleanup func that must be deferred by the caller.
func (h *ScanHub) Register(sessionID, ip, userAgent string) (<-chan []byte, func()) {
	ch := make(chan []byte, 8)
	h.mu.Lock()
	h.conns[sessionID] = &scanConn{ch: ch, ip: ip, userAgent: userAgent}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		if c, ok := h.conns[sessionID]; ok && c.ch == ch {
			delete(h.conns, sessionID)
			close(ch)
		}
		h.mu.Unlock()
	}
}

// Send pushes a message to a connected phone. Returns false if the session is
// not currently connected (non-blocking drop on a full buffer). The read lock
// is held across the (non-blocking) send so a concurrent Revoke or cleanup
// cannot close the channel underneath it.
func (h *ScanHub) Send(sessionID string, msg []byte) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	c, ok := h.conns[sessionID]
	if !ok {
		return false
	}
	select {
	case c.ch <- msg:
		return true
	default:
		return false
	}
}

// scanSessionRevokedMsg tells the phone its session is gone for good (the
// user left the team or was deactivated, or the desktop ended the session), so
// it shows the expired screen instead of reconnecting.
var scanSessionRevokedMsg = []byte(`{"type":"session_revoked"}`)

// Revoke ends a phone's live stream for a session whose row has been deleted:
// it queues a session_revoked message (best effort) and closes the channel, so
// the stream handler drains the message and returns. A no-op when no phone is
// connected.
func (h *ScanHub) Revoke(sessionID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c, ok := h.conns[sessionID]
	if !ok {
		return
	}
	select {
	case c.ch <- scanSessionRevokedMsg:
	default:
	}
	delete(h.conns, sessionID)
	close(c.ch)
}

// IsConnected returns true if the phone for the given session has an open SSE
// connection.
func (h *ScanHub) IsConnected(sessionID string) bool {
	h.mu.RLock()
	_, ok := h.conns[sessionID]
	h.mu.RUnlock()
	return ok
}

// PhoneInfo returns the IP and User-Agent stored at registration time.
func (h *ScanHub) PhoneInfo(sessionID string) (ip, userAgent string) {
	h.mu.RLock()
	if c, ok := h.conns[sessionID]; ok {
		ip, userAgent = c.ip, c.userAgent
	}
	h.mu.RUnlock()
	return
}
