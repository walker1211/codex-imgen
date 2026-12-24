package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/codex"
)

type deliveryRunner struct {
	data  []byte
	calls atomic.Int32
}

func (r *deliveryRunner) Run(_ context.Context, req codex.Request) (codex.RunResult, error) {
	for i, arg := range req.Args {
		if arg == "--image" {
			data, err := os.ReadFile(req.Args[i+1])
			if err != nil || !bytes.Equal(data, r.data) {
				return codex.RunResult{}, fmt.Errorf("reference missing")
			}
		}
	}
	thread := fmt.Sprintf("frame-%d", r.calls.Add(1))
	dir := filepath.Join(req.CodexHome, "generated_images", thread)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return codex.RunResult{}, err
	}
	if err := os.WriteFile(filepath.Join(dir, "out.png"), r.data, 0600); err != nil {
		return codex.RunResult{}, err
	}
	return codex.RunResult{Stdout: fmt.Sprintf(`{"type":"thread.started","thread_id":"%s"}`, thread)}, nil
}

func TestRealtimeCodexReportsVerifiedMIMEWithoutDeliveryDir(t *testing.T) {
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewGray(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatal(err)
	}
	webp, err := base64.StdEncoding.DecodeString("UklGRh4AAABXRUJQVlA4TBEAAAAvAQAAAAdQmkrUqv+BiOh/AAA=")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mime string
		data []byte
	}{
		{"image/jpeg", jpg.Bytes()},
		{"image/webp", webp},
	} {
		t.Run(tc.mime, func(t *testing.T) {
			b := backend.BuiltinCodex{CodexHome: t.TempDir(), Runner: &deliveryRunner{data: tc.data}, CleanupSourceThreadDir: true}
			server := NewServerWithOptions(stubService{}, ServerOptions{Realtime: RealtimeOptions{Enabled: true, Generator: b}})
			conn, events, cleanup := dialRealtimeWebSocket(t, server)
			defer cleanup()
			writeRealtimeStart(t, conn, RealtimeStartRequest{Type: "generate.start", Items: []RealtimeItem{{ID: "one", Prompt: "test", Count: 1}}})
			assertEventType(t, readRealtimeEvent(t, events), "session.started")
			assertEventType(t, readRealtimeEvent(t, events), "item.started")
			event := readRealtimeEvent(t, events)
			assertEventType(t, event, "image.completed")
			assertEventType(t, readRealtimeEvent(t, events), "session.completed")
			if event.MIME != tc.mime {
				t.Fatalf("reported %q, want %q", event.MIME, tc.mime)
			}
			path := filepath.Join(b.CodexHome, "generated_images", "frame-1", "out.png")
			if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, tc.data) || event.Path != path {
				t.Fatal("unexpected source path or contents")
			}
		})
	}
}

func TestRealtimeCodexOnlyStartupFailureIsRetryable(t *testing.T) {
	for _, tc := range []struct {
		command   string
		retryable bool
	}{
		{filepath.Join(t.TempDir(), "missing-private-command"), true},
		{filepath.Join("..", "..", "testdata", "codex-thread-fail.sh"), false},
	} {
		b := backend.BuiltinCodex{Command: tc.command, CodexHome: t.TempDir()}
		h := realtimeWSHandler{options: RealtimeOptions{Generator: b}}
		events := make(chan realtimeWorkerEvent, 3)
		h.runItem(t.Context(), RealtimeStartRequest{}, h.realtimeLimits(), "session", 0, RealtimeItem{ID: "one", Count: 1}, events)
		if len(events) != 2 || (<-events).event.Type != "item.started" {
			t.Fatal("unexpected event sequence")
		}
		failed := (<-events).event
		if failed.Type != "item.failed" || failed.Error != "generation failed" || failed.Retryable != tc.retryable {
			t.Fatalf("expected sanitized item failure with retryable=%t", tc.retryable)
		}
	}
}

// Force the item without inputs to finish and prune before the reader starts.
type orderedFrame struct {
	queue backend.Generator
	after chan struct{}
}

func (q orderedFrame) Generate(ctx context.Context, req backend.GenerateRequest) (backend.GenerateResult, error) {
	if strings.Contains(req.Prompt, "reader") {
		select {
		case <-q.after:
		case <-ctx.Done():
			return backend.GenerateResult{}, ctx.Err()
		}
	} else {
		defer close(q.after)
	}
	return q.queue.Generate(ctx, req)
}

func TestRealtimeProtectsAllFrameInputsBeforePruning(t *testing.T) {
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"ordered", "shared-queue"} {
		t.Run(mode, func(t *testing.T) {
			b := backend.BuiltinCodex{CodexHome: t.TempDir(), Runner: &deliveryRunner{data: raw.Bytes()}, DeliveryDir: t.TempDir(), DeliveryMaxFiles: 1}
			old, err := b.Generate(t.Context(), backend.GenerateRequest{})
			if err != nil {
				t.Fatal(err)
			}
			q := backend.NewQueuedGenerator(b, 1)
			if mode == "ordered" {
				q = orderedFrame{q, make(chan struct{})}
			}
			options := RealtimeOptions{Enabled: true, Generator: q, MaxSessions: 1}
			state := newRealtimeSharedState(options)
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				serveWebSocket(w, r, &realtimeWSHandler{options: options, state: state})
			})
			conn, events, cleanup := dialRealtimeWebSocket(t, handler)
			defer cleanup()
			writeRealtimeStart(t, conn, RealtimeStartRequest{Type: "generate.start", Items: []RealtimeItem{{ID: "a", Prompt: "first", Count: 1}, {ID: "b", Prompt: "reader", Count: 1, Images: []string{old.Path}}}})
			for {
				ev := readRealtimeEvent(t, events)
				if ev.Type == "item.failed" || ev.Type == "session.failed" {
					t.Fatal("frame lost an input")
				}
				if ev.Type == "session.completed" {
					if ev.Completed != 2 || ev.Failed != 0 {
						t.Fatal("incomplete frame")
					}
					break
				}
			}
			// session.completed is sent before deferred batch cleanup. Wait for
			// the session slot to be released before TempDir removes the files.
			select {
			case state.sessions <- struct{}{}:
				state.releaseSession()
			case <-time.After(3 * time.Second):
				t.Fatal("realtime batch cleanup did not finish")
			}
			if _, err := os.Stat(old.Path); err != nil {
				t.Fatal("frame input was pruned")
			}
		})
	}
}
