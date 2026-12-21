package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/result"
)

type rejectTokenTransport struct{ t *testing.T }

func (c rejectTokenTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.t.Error("unsafe service URL reached transport")
	return nil, context.Canceled
}
func TestLocalTokenCannotBeRedirectedByAddress(t *testing.T) {
	for _, base := range []string{"http://127.0.0.1:82@other.invalid:80", "http://user@127.0.0.1:8080", "http://other.invalid:80"} {
		client := Client{BaseURL: base, ServiceAuth: "test-only", HTTP: &http.Client{Transport: rejectTokenTransport{t}}}
		if _, err := client.ListJobs(t.Context(), 1); err == nil {
			t.Fatal("accepted unsafe base")
		}
	}
}

type halfComplete struct{}

func (halfComplete) Generate(ctx context.Context, req backend.GenerateRequest) (backend.GenerateResult, error) {
	if req.ImageIndex != 0 {
		return backend.GenerateResult{}, context.DeadlineExceeded
	}
	return backend.GenerateResult{Path: "boat.png", Usage: &result.ImageUsage{TotalTokens: 854}}, nil
}

func TestRealtimePartialDeliveryNotRetryable(t *testing.T) {
	options := RealtimeOptions{Generator: halfComplete{}, DefaultItemTimeout: time.Second}
	h := realtimeWSHandler{options: options}
	events := make(chan realtimeWorkerEvent, 4)
	h.runItem(t.Context(), RealtimeStartRequest{}, options, "session", 0, RealtimeItem{ID: "boat", Count: 2}, events)
	if len(events) != 3 {
		t.Fatal("unexpected event count")
	}
	<-events
	b, err := json.Marshal((<-events).event)
	var ev RealtimeEvent
	if err != nil || json.Unmarshal(b, &ev) != nil || ev.Usage == nil || ev.Usage.TotalTokens != 854 {
		t.Fatal("missing usage")
	}
	last := (<-events).event
	if last.Type != "item.failed" || last.Retryable {
		t.Fatal("unsafe item replay")
	}
}
