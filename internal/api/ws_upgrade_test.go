package api

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lxzan/gws"
	"github.com/walker1211/codex-imgen/internal/notify"
)

func TestWebSocketRouteRejectsPlainHTTPWithUpgradeExpectation(t *testing.T) {
	server := NewServer(stubService{})
	req := httptest.NewRequest("GET", "/ws?job_id=job_1", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	resp := httptest.NewRecorder()

	server.ServeHTTP(resp, req)
	if resp.Code == 501 {
		t.Fatalf("expected real websocket upgrade path, got placeholder response")
	}
	if strings.Contains(resp.Body.String(), "reserved") {
		t.Fatalf("body = %q", resp.Body.String())
	}
}

func TestRealtimeWebSocketRouteRejectsWhenDisabled(t *testing.T) {
	generator := newBlockingRealtimeGenerator("disabled")
	server := NewServerWithOptions(stubService{}, ServerOptions{Realtime: RealtimeOptions{Enabled: false, Generator: generator}})
	req := httptest.NewRequest("GET", "/v1/realtime/generate/ws", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	resp := httptest.NewRecorder()

	server.ServeHTTP(resp, req)

	if resp.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d body=%q", resp.Code, http.StatusServiceUnavailable, resp.Body.String())
	}
	if !strings.Contains(resp.Body.String(), "realtime disabled") {
		t.Fatalf("body = %q, want disabled response", resp.Body.String())
	}
	assertNoGeneratorStart(t, generator.started)
}

func TestRealtimeWebSocketRouteRejectsWhenDisabledWithoutGenerator(t *testing.T) {
	server := NewServerWithOptions(stubService{}, ServerOptions{Realtime: RealtimeOptions{Enabled: false}})
	req := httptest.NewRequest("GET", "/v1/realtime/generate/ws", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	resp := httptest.NewRecorder()

	server.ServeHTTP(resp, req)

	if resp.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d body=%q", resp.Code, http.StatusServiceUnavailable, resp.Body.String())
	}
	if !strings.Contains(resp.Body.String(), "realtime disabled") {
		t.Fatalf("body = %q, want disabled response", resp.Body.String())
	}
}

func TestRealtimeWebSocketRouteUpgradesWithoutJobID(t *testing.T) {
	server := NewServer(stubService{})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen returned error: %v", err)
	}
	defer ln.Close()
	httpServer := &http.Server{Handler: server}
	go httpServer.Serve(ln)
	defer httpServer.Close()

	conn, _, err := gws.NewClient(&gws.BuiltinEventHandler{}, &gws.ClientOption{Addr: "ws://" + ln.Addr().String() + "/v1/realtime/generate/ws"})
	if err != nil {
		t.Fatalf("NewClient returned error: %v", err)
	}
	defer conn.NetConn().Close()
}

func TestWebSocketRejectsInvalidHandshakeBeforeHijack(t *testing.T) {
	var logs bytes.Buffer
	server := httptest.NewUnstartedServer(NewServerWithNotifier(stubService{}, notify.NewWebSocketHub()))
	server.Config.ErrorLog = log.New(&logs, "", 0)
	server.Start()
	defer server.Close()
	for _, path := range []string{"/ws?job_id=test", "/v1/realtime/generate/ws"} {
		for _, tc := range []struct{ header, value string }{
			{"method", http.MethodPost},
			{"Connection", "NotUpgrade"},
			{"Upgrade", "private-protocol"},
			{"Sec-WebSocket-Key", ""},
			{"Sec-WebSocket-Key", "private-key"},
			{"Sec-WebSocket-Version", "private-version"},
		} {
			req, err := http.NewRequestWithContext(t.Context(), "GET", server.URL+path, nil)
			if err != nil {
				t.Fatal("create handshake request")
			}
			req.Header.Set("Connection", "keep-alive, Upgrade")
			req.Header.Set("Upgrade", "websocket")
			req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
			req.Header.Set("Sec-WebSocket-Version", "13")
			if tc.header == "method" {
				req.Method = tc.value
			} else {
				req.Header.Set(tc.header, tc.value)
			}
			resp, err := server.Client().Do(req)
			if err != nil {
				t.Fatal("handshake request failed")
			}
			var body []byte
			if resp.StatusCode == http.StatusBadRequest {
				body, err = io.ReadAll(resp.Body)
			}
			resp.Body.Close()
			if err != nil || resp.StatusCode != http.StatusBadRequest || string(body) != "WebSocket upgrade failed\n" {
				t.Errorf("%s %s: expected fixed 400 response, got status %d", path, tc.header, resp.StatusCode)
			}
		}
	}
	server.Close()
	if logs.Len() != 0 {
		t.Error("unexpected server diagnostics during rejected upgrades")
	}
}

type upgradeRecorder struct {
	*httptest.ResponseRecorder
	taken bool
}

func (w *upgradeRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if !w.taken {
		return nil, nil, errors.New("private hijack error")
	}
	conn, peer := net.Pipe()
	peer.Close() // Force gws to fail its write after taking the connection.
	return conn, bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn)), nil
}

func TestWebSocketOnlyWritesErrorBeforeHijack(t *testing.T) {
	server := NewServerWithNotifier(stubService{}, notify.NewWebSocketHub())
	for _, path := range []string{"/ws?job_id=test", "/v1/realtime/generate/ws"} {
		for _, taken := range []bool{false, true} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Connection", "Upgrade")
			req.Header.Set("Upgrade", "websocket")
			req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
			req.Header.Set("Sec-WebSocket-Version", "13")
			w := &upgradeRecorder{httptest.NewRecorder(), taken}
			w.Code = 0 // Distinguish no HTTP write from an explicit 200.
			server.ServeHTTP(w, req)
			if taken {
				if w.Code != 0 || w.Body.Len() != 0 {
					t.Error("wrote to HTTP after hijack")
				}
			} else if w.Code != http.StatusInternalServerError || w.Body.String() != "WebSocket upgrade failed\n" {
				t.Error("hijack failure missing safe HTTP error")
			}
		}
	}
}
