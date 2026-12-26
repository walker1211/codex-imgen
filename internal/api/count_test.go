package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lxzan/gws"
	"github.com/walker1211/codex-imgen/internal/backend"
)

var requestCases = []struct {
	name, field string
	want        int
}{
	{"omitted", "", 1},
	{"empty-list", `,"images":[]`, 1},
	{"empty-image", `,"images":[""]`, 0},
	{"blank-after-valid", `,"images":["valid.png","  "]`, 0},
	{"null-image", `,"images":[null]`, 0},
	{"null-images", `,"images":null`, 0},
	{"duplicate-images", `,"images":[""],"images":[]`, 0},
	{"one", `,"count":1`, 1},
	{"two", `,"count":2`, 2},
	{"zero", `,"count":0`, 0},
	{"negative", `,"count":-1`, 0},
	{"null", `,"count":null`, 0},
	{"fraction", `,"count":1.5`, 0},
	{"string", `,"count":"1"`, 0},
	{"duplicate-invalid", `,"count":0,"count":1`, 0},
}

type countService struct {
	stubService
	calls, count int
}

func (s *countService) CreateJob(req CreateJobRequest) (CreateJobResult, error) {
	s.calls++
	s.count = req.Count
	return CreateJobResult{JobID: "test", Status: "queued"}, nil
}

func TestCreateJobCountOnWire(t *testing.T) {
	for _, tc := range requestCases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &countService{}
			req := httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(`{"prompt":"test"`+tc.field+`}`))
			resp := httptest.NewRecorder()
			NewServer(svc).ServeHTTP(resp, req)
			if tc.want == 0 {
				var env Envelope
				if resp.Code != http.StatusBadRequest || svc.calls != 0 || json.Unmarshal(resp.Body.Bytes(), &env) != nil || env.Error == nil || env.Error.Code != "invalid_argument" {
					t.Fatalf("invalid request: status=%d jobs=%d", resp.Code, svc.calls)
				}
			} else if resp.Code != http.StatusOK || svc.calls != 1 || svc.count != tc.want {
				t.Fatalf("status=%d jobs=%d count=%d", resp.Code, svc.calls, svc.count)
			}
		})
	}
}

func TestCreateJobRejectsTrailingCountObject(t *testing.T) {
	svc := &countService{}
	req := httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(`{"prompt":"test"}{"count":0}`))
	resp := httptest.NewRecorder()
	NewServer(svc).ServeHTTP(resp, req)
	if resp.Code != http.StatusBadRequest || svc.calls != 0 {
		t.Fatalf("trailing count: status=%d jobs=%d", resp.Code, svc.calls)
	}
}

type countGenerator struct{ calls atomic.Int32 }

func (g *countGenerator) Generate(context.Context, backend.GenerateRequest) (backend.GenerateResult, error) {
	g.calls.Add(1)
	return backend.GenerateResult{Path: "test.png"}, nil
}

func TestRealtimeCountOnWire(t *testing.T) {
	for _, tc := range requestCases {
		t.Run(tc.name, func(t *testing.T) {
			gen := &countGenerator{}
			server := NewServerWithOptions(stubService{}, ServerOptions{Realtime: RealtimeOptions{Enabled: true, Generator: gen, MaxCountPerItem: 2}})
			conn, events, closeConn := dialRealtimeWebSocketRaw(t, server)
			defer closeConn()
			// A bad second item must prevent even the first one from running.
			items := `{"id":"second","prompt":"test"` + tc.field + `}`
			if tc.want == 0 {
				items = `{"id":"first","prompt":"valid"},` + items
			}
			data := `{"type":"generate.start","items":[` + items + `],"client_request_id":"cid"}`
			if err := conn.WriteMessage(gws.OpcodeText, []byte(data)); err != nil {
				t.Fatal("frame write failed")
			}
			first := readRawRealtimeEvent(t, events)
			if tc.want == 0 {
				if string(first["type"]) != `"session.failed"` || string(first["client_request_id"]) != `"cid"` || string(first["retryable"]) != "false" || gen.calls.Load() != 0 {
					t.Fatalf("invalid request: first event=%s calls=%d", first["type"], gen.calls.Load())
				}
				return
			}
			if string(first["type"]) != `"session.started"` {
				t.Fatal("valid session rejected")
			}
			for {
				event := readRawRealtimeEvent(t, events)
				if string(event["type"]) == `"session.completed"` {
					break
				}
			}
			if got := int(gen.calls.Load()); got != tc.want {
				t.Fatalf("got %d calls, want %d", got, tc.want)
			}
		})
	}
}

func TestGoRequestsOmitZeroCount(t *testing.T) {
	for _, v := range []any{CreateJobRequest{Prompt: "test"}, RealtimeItem{ID: "test", Prompt: "test"}} {
		data, err := json.Marshal(v)
		if err != nil || strings.Contains(string(data), `"count"`) {
			t.Fatalf("%T emitted count for default request", v)
		}
	}
}

func TestInvalidPromptRejectsJobAndWholeRealtimeFrame(t *testing.T) {
	for _, tc := range []struct{ name, item string }{
		{"missing", `{}`},
		{"null", `{"prompt":null}`},
		{"empty", `{"prompt":""}`},
		{"blank", `{"prompt":" \t\u3000"}`},
		{"null-after-valid", `{"prompt":"private","prompt":null}`},
		{"blank-before-valid", `{"prompt":" ", "PROMPT":"private"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &countService{}
			gen := &countGenerator{}
			server := NewServerWithOptions(svc, ServerOptions{Realtime: RealtimeOptions{Enabled: true, Generator: gen, PromptPrefix: "$imagegen"}})
			resp := httptest.NewRecorder()
			server.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(tc.item)))
			if resp.Code != http.StatusBadRequest || svc.calls != 0 || strings.Contains(resp.Body.String(), "private") {
				t.Errorf("invalid prompt: status=%d jobs=%d", resp.Code, svc.calls)
			}
			conn, events, closeConn := dialRealtimeWebSocketRaw(t, server)
			defer closeConn()
			data := `{"type":"generate.start","items":[{"id":"one","prompt":"valid"},` + tc.item + `],"client_request_id":"cid"}`
			if err := conn.WriteMessage(gws.OpcodeText, []byte(data)); err != nil {
				t.Fatal("frame write failed")
			}
			first := readRawRealtimeEvent(t, events)
			if string(first["type"]) != `"session.failed"` || string(first["client_request_id"]) != `"cid"` || string(first["retryable"]) != "false" || string(first["error"]) != `"prompt is required"` || gen.calls.Load() != 0 {
				t.Errorf("invalid frame was not safely rejected: calls=%d", gen.calls.Load())
			}
		})
	}
}

func TestRealtimeMissingPromptCannotReuseEarlierItem(t *testing.T) {
	var req RealtimeStartRequest
	if json.Unmarshal([]byte(`{"items":[{"prompt":"private"}],"items":[{}]}`), &req) == nil {
		t.Fatal("missing prompt inherited an earlier value")
	}
}

func TestConcurrencyRejectedBeforeDispatch(t *testing.T) {
	for _, raw := range []string{"-1", "null", `-1,"concurrency":1`} {
		gen := &countGenerator{}
		svc := &countService{}
		server := NewServerWithOptions(svc, ServerOptions{Realtime: RealtimeOptions{Enabled: true, Generator: gen}})
		req := httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(`{"prompt":"test","concurrency":`+raw+`}`))
		resp := httptest.NewRecorder()
		server.ServeHTTP(resp, req)
		if resp.Code != http.StatusBadRequest || svc.calls != 0 {
			t.Fatal("invalid job concurrency dispatched")
		}
		conn, events, closeConn := dialRealtimeWebSocketRaw(t, server)
		frame := `{"type":"generate.start","items":[{"id":"one","prompt":"test"}],"max_concurrency":` + strings.ReplaceAll(raw, "concurrency", "max_concurrency") + `}`
		if err := conn.WriteMessage(gws.OpcodeText, []byte(frame)); err != nil {
			t.Fatal(err)
		}
		first := readRawRealtimeEvent(t, events)
		closeConn()
		if string(first["type"]) != `"session.failed"` || string(first["retryable"]) != "false" || gen.calls.Load() != 0 {
			t.Fatal("invalid session concurrency dispatched")
		}
	}
	var job CreateJobRequest
	if json.Unmarshal([]byte(`{"prompt":"test","concurrency":0}`), &job) != nil || job.Concurrency != 0 {
		t.Fatal("legacy zero default unavailable")
	}
}
