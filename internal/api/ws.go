package api

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/lxzan/gws"
	"github.com/walker1211/codex-imgen/internal/notify"
)

type wsHandler struct {
	gws.BuiltinEventHandler
	jobID  string
	hub    *notify.WebSocketHub
	connID string
}

func (h *wsHandler) OnOpen(socket *gws.Conn) {
	if socket != nil {
		_ = socket.SetDeadline(time.Now().Add(30 * time.Second))
	}
	h.connID = h.hub.Add(h.jobID, socket)
}

func (h *wsHandler) OnClose(socket *gws.Conn, err error) {
	if h.connID != "" {
		h.hub.Remove(h.jobID, h.connID)
	}
}

func handleWebSocket(hub *notify.WebSocketHub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		jobID := r.URL.Query().Get("job_id")
		if jobID == "" {
			http.Error(w, "job_id is required", http.StatusBadRequest)
			return
		}
		if hub == nil {
			http.Error(w, "websocket hub is not configured", http.StatusServiceUnavailable)
			return
		}
		handler := &wsHandler{jobID: jobID, hub: hub}
		serveWebSocket(w, r, handler)
	}
}

// Validate before handing off the connection. After a successful Hijack,
// only gws may write to the connection, including on upgrade failure.
func serveWebSocket(w http.ResponseWriter, r *http.Request, handler gws.Event) {
	h, ok := w.(http.Hijacker)
	if !ok || !validWebSocketHandshake(r) {
		http.Error(w, "WebSocket upgrade failed", http.StatusBadRequest)
		return
	}
	raw, rw, err := h.Hijack()
	if err != nil {
		if !errors.Is(err, http.ErrHijacked) {
			http.Error(w, "WebSocket upgrade failed", http.StatusInternalServerError)
		}
		return
	}
	conn, err := gws.NewUpgrader(handler, &gws.ServerOption{}).UpgradeFromConn(raw, rw.Reader, r)
	if err == nil {
		go conn.ReadLoop()
	}
}

func validWebSocketHandshake(r *http.Request) bool {
	h := r.Header
	if r.Method != http.MethodGet || r.ProtoMajor != 1 || r.ProtoMinor < 1 ||
		len(h.Values("Upgrade")) != 1 || !strings.EqualFold(h.Get("Upgrade"), "websocket") ||
		len(h.Values("Sec-WebSocket-Version")) != 1 || h.Get("Sec-WebSocket-Version") != "13" {
		return false
	}
	key := h.Get("Sec-WebSocket-Key")
	if len(h.Values("Sec-WebSocket-Key")) != 1 || len(key) != 24 {
		return false
	}
	if raw, err := base64.StdEncoding.Strict().DecodeString(key); err != nil || len(raw) != 16 {
		return false
	}
	for _, value := range h.Values("Connection") {
		for token := range strings.SplitSeq(value, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "Upgrade") {
				// gws only inspects the first Connection header.
				h.Set("Connection", "Upgrade")
				return true
			}
		}
	}
	return false
}
