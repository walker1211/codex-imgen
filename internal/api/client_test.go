package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestServiceClientRejectsRedirects(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var received atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				received.Add(1)
				if r.URL.Path == "/redirected" {
					_, _ = io.WriteString(w, `{"ok":true,"data":{"job_id":"replayed"}}`)
					return
				}
				w.Header().Set("Location", "/redirected")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"ok":true,"data":{"job_id":"false-success"}}`)
			}))
			defer server.Close()

			shared := server.Client()
			for _, token := range []string{"", "test-only"} {
				c := Client{HTTP: shared, BaseURL: server.URL, ServiceAuth: token}
				for _, invoke := range []func() error{
					func() error { _, err := c.CreateJob(t.Context(), CreateJobRequest{Prompt: "test"}); return err },
					func() error { return c.CancelJob(t.Context(), "job") },
					func() error { _, err := c.GetJob(t.Context(), "job"); return err },
					func() error { _, err := c.ListJobs(t.Context(), 1); return err },
				} {
					received.Store(0)
					err := invoke()
					if received.Load() != 1 || err == nil || !strings.Contains(err.Error(), fmt.Sprintf("HTTP %d", status)) {
						t.Errorf("requests=%d, want a single request and a redirect error with status", received.Load())
					}
				}
			}
			if shared.CheckRedirect != nil {
				t.Error("mutated caller's HTTP client")
			}
		})
	}
}

type serviceTransport func(*http.Request) (*http.Response, error)

func (f serviceTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestServiceClientTransportErrorsAreSafe(t *testing.T) {
	for _, tc := range []struct {
		cause error
		want  string
	}{
		{errors.New("private-transport"), "service request failed"},
		{fmt.Errorf("private-transport: %w", context.DeadlineExceeded), "deadline exceeded"},
		{fmt.Errorf("private-transport: %w", context.Canceled), "canceled"},
	} {
		calls := 0
		c := Client{BaseURL: "http://private-target.invalid", HTTP: &http.Client{Transport: serviceTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			if req.GetBody != nil {
				t.Error("submit body is replayable")
			}
			return nil, tc.cause
		})}}
		_, err := c.CreateJob(t.Context(), CreateJobRequest{Prompt: "fixture"})
		if calls != 1 || err == nil || strings.Contains(err.Error(), "private") || !strings.Contains(err.Error(), tc.want) {
			t.Error("transport error was exposed or lost its safe cause")
		}
	}
}

func TestServiceClientResponseErrorsAreSafe(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   string
	}{
		{400, `{"error":{"code":"invalid_argument","message":"private"}}`, "invalid job request"},
		{401, "private", "authentication failed"},
		{404, `{"error":{"code":"not_found","message":"private"}}`, "job not found"},
		{409, `{"error":{"code":"job_finished","message":"private"}}`, "job already finished"},
		{429, `{"error":{"code":"reference_capacity","message":"private"}}`, "too many active image references"},
		{500, `{"error":{"code":"internal_error","message":"private"}}`, "internal service error"},
		{503, `{"error":{"code":"private-code","message":"private"}}`, "service request failed"},
		{502, "private", "service request failed"},
		{200, `{"ok":false,"error":{"code":"private-code","message":"private"}}`, "service request failed"},
		{200, "private", "invalid service response"},
		{200, `{"ok":true,"data":{"count":"private"}}`, "invalid service response"},
	} {
		c := Client{BaseURL: "http://private-target.invalid", HTTP: &http.Client{Transport: serviceTransport(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})}}
		_, err := c.GetJob(t.Context(), "job")
		if err == nil || strings.Contains(err.Error(), "private") || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), fmt.Sprintf("HTTP %d", tc.status)) {
			t.Errorf("missing safe error for HTTP %d, expected %q", tc.status, tc.want)
		}
	}
}

func TestServiceClientChecksSuccessPayloadWithoutReplay(t *testing.T) {
	for _, tc := range []struct {
		operation, body string
		valid           bool
	}{
		{"create", `{"ok":true,"data":null}`, false},
		{"create", `{"ok":false,"ok":true,"data":{"job_id":"job","status":"queued"}}`, false},
		{"create", `{"ok":false,"Ok":true,"data":{"job_id":"job","status":"queued"}}`, false},
		{"create", `{"ok":true,"data":null,"DATA":{"job_id":"job","status":"queued"}}`, false},
		{"create", `{"ok":true,"error":{"message":"private"},"ERROR":null,"data":{"job_id":"job","status":"queued"}}`, false},
		{"get", `{"ok":true,"data":{"job_id":"other","JOB_ID":"job","status":"running"}}`, false},
		{"cancel", `{"ok":true,"data":{"job_id":"job","status":"cancelled","status":null}}`, false},
		{"cancel", `{"ok":true,"data":{"job_id":"job","status":"cancelled","StaTus":null}}`, false},
		{"list", `{"ok":true,"data":[{"job_id":"job","status":"queued","sta\u0074us":null}]}`, false},
		{"list", `{"ok":true,"data":[{"job_id":"a","status":"queued"},{"job_id":"b","status":"completed"}]}`, true},
		{"create", `{"ok":true,"data":{"job_id":"  ","status":"queued"}}`, false},
		{"create", `{"ok":true,"data":{"status":"queued"}}`, false},
		{"create", `{"ok":true,"data":{"job_id":"job","status":"queued"}}{}`, false},
		{"create", `{"ok":true,"data":{"job_id":"job","status":"queued"},"error":{"message":"private"}}`, false},
		{"create", `{"ok":true,"data":{"job_id":"job","status":"queued"}}`, true},
		{"get", `{"ok":true,"data":null}`, false},
		{"get", `{"ok":true,"data":{"job_id":"other","status":"completed"}}`, false},
		{"get", `{"ok":true,"data":{"job_id":"job","status":"running"}}`, true},
		{"cancel", `{"ok":true}`, false},
		{"cancel", `{"ok":true,"data":null}`, false},
		{"cancel", `{"ok":true,"data":{}}`, false},
		{"cancel", `{"ok":true,"data":{"job_id":"other","status":"cancelled"}}`, false},
		{"cancel", `{"ok":true,"data":{"job_id":"job","status":"running"}}`, false},
		{"cancel", `{"ok":true,"data":{"job_id":"job","status":"cancelled"}}`, true},
		{"list", `{"ok":true,"data":null}`, true},
		{"list", `{"ok":true,"data":[]}`, true},
		{"list", `{"ok":true,"data":[{}]}`, false},
	} {
		calls := 0
		c := Client{BaseURL: "http://private-target.invalid", HTTP: &http.Client{Transport: serviceTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})}}
		var err error
		switch tc.operation {
		case "create":
			_, err = c.CreateJob(t.Context(), CreateJobRequest{Prompt: "fixture"})
		case "get":
			_, err = c.GetJob(t.Context(), "job")
		case "cancel":
			err = c.CancelJob(t.Context(), "job")
		case "list":
			_, err = c.ListJobs(t.Context(), 1)
		}
		if calls != 1 || (err == nil) != tc.valid || (err != nil && err.Error() != "invalid service response (HTTP 200)") {
			t.Errorf("%s: calls=%d, expected payload validity %t", tc.operation, calls, tc.valid)
		}
	}
}

func TestServiceClientBoundsWaitingForResponseEnd(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"ok":true,"data":{"job_id":"job","status":"queued"}}`)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	for _, mode := range []string{"client timeout", "caller timeout"} {
		t.Run(mode, func(t *testing.T) {
			calls.Store(0)
			shared := &http.Client{}
			ctx := t.Context()
			if mode == "caller timeout" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 200*time.Millisecond)
				defer cancel()
			} else {
				shared.Timeout = 200 * time.Millisecond
			}
			initial := shared.Timeout
			c := Client{HTTP: shared, BaseURL: server.URL}
			_, err := c.CreateJob(ctx, CreateJobRequest{Prompt: "fixture"})
			if !errors.Is(err, context.DeadlineExceeded) || RequestRejected(err) || calls.Load() != 1 || shared.Timeout != initial {
				t.Error("response end did not honor timeout without replay")
			}
		})
	}
}

func TestServiceClientResponseBudget(t *testing.T) {
	var calls int
	body := strings.NewReader(`{"ok":true,"data":{"job_id":"job","status":"queued"}}` + strings.Repeat(" ", maxServiceResponseBytes))
	shared := &http.Client{Transport: serviceTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		deadline, ok := req.Context().Deadline()
		if !ok || time.Until(deadline) > time.Minute {
			t.Error("no bounded default timeout")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(body)}, nil
	})}
	c := Client{HTTP: shared, BaseURL: "http://example.invalid"}
	_, err := c.CreateJob(t.Context(), CreateJobRequest{Prompt: "fixture"})
	if err == nil || RequestRejected(err) || body.Len() == 0 || calls != 1 || shared.Timeout != 0 {
		t.Fatal("oversized response was not bounded with an uncertain submission outcome")
	}
}

func TestServiceClientKeepsInputsOnUntrackedDialError(t *testing.T) {
	transport := serviceTransport(func(req *http.Request) (*http.Response, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("private dial details")}
	})
	client := Client{BaseURL: "http://localhost", HTTP: &http.Client{Transport: transport}}
	_, err := client.CreateJob(t.Context(), CreateJobRequest{Prompt: "fixture"})
	if err == nil || RequestRejected(err) || err.Error() != "service request failed" {
		t.Fatal("custom transport failure cannot prove submission was rejected")
	}
}

func TestServiceClientKeepsInputsAfterReusedConnectionDrops(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"ok":true,"data":[]}`)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		panic(http.ErrAbortHandler)
	}))
	defer srv.Close()
	client := Client{BaseURL: srv.URL}
	if _, err := client.ListJobs(t.Context(), 1); err != nil {
		t.Fatal("failed to prepare reusable connection")
	}
	var reused atomic.Bool
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		reused.Store(info.Reused)
	}})
	_, err := client.CreateJob(ctx, CreateJobRequest{Prompt: "fixture"})
	if !reused.Load() || calls.Load() != 2 || err == nil || RequestRejected(err) {
		t.Fatal("submission must stay uncertain after connection reuse and disconnection")
	}
}
