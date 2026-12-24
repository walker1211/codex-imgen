package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// The service returns job metadata and file paths, never image bytes.
const (
	serviceTimeout          = 30 * time.Second
	maxServiceResponseBytes = 4 << 20
)

type rejectedRequest struct{ error }

func (e rejectedRequest) Unwrap() error { return e.error }

// RequestRejected reports whether staged inputs can be rolled back safely.
// Once a connection has been obtained, transport failures leave submission
// uncertain even if the final error mentions dialing another connection.
func RequestRejected(err error) bool {
	var rejected rejectedRequest
	return errors.As(err, &rejected)
}

type Client struct {
	ServiceAuth string
	BaseURL     string
	HTTP        *http.Client
}

func (c Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c Client) CreateJob(ctx context.Context, req CreateJobRequest) (CreateJobResult, error) {
	var result CreateJobResult
	err := c.doJSON(ctx, http.MethodPost, "/v1/jobs", req, &result, func() bool {
		return validJob(result.JobID, result.Status)
	})
	if err != nil {
		return CreateJobResult{}, err
	}
	return result, nil
}

func (c Client) GetJob(ctx context.Context, jobID string) (JobStatus, error) {
	var result JobStatus
	err := c.doJSON(ctx, http.MethodGet, "/v1/jobs/"+jobID, nil, &result, func() bool {
		return result.JobID == jobID && validJob(result.JobID, result.Status)
	})
	if err != nil {
		return JobStatus{}, err
	}
	return result, nil
}

func (c Client) ListJobs(ctx context.Context, limit int) ([]JobSummary, error) {
	var result []JobSummary
	path := "/v1/jobs"
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	err := c.doJSON(ctx, http.MethodGet, path, nil, &result, func() bool {
		// A service with no jobs can encode its nil slice as null.
		for _, job := range result {
			if !validJob(job.JobID, job.Status) {
				return false
			}
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (c Client) CancelJob(ctx context.Context, jobID string) error {
	var result CreateJobResult
	return c.doJSON(ctx, http.MethodPost, "/v1/jobs/"+jobID+"/cancel", nil, &result, func() bool {
		return strings.TrimSpace(jobID) != "" && result.JobID == jobID && result.Status == "cancelled"
	})
}

func validJob(id, status string) bool {
	return strings.TrimSpace(id) != "" && strings.TrimSpace(status) != ""
}

func (c Client) doJSON(ctx context.Context, method string, path string, request any, out any, valid func() bool) error {
	var body *bytes.Reader
	if request == nil {
		body = bytes.NewReader(nil)
	} else {
		payload, err := json.Marshal(request)
		if err != nil {
			return rejectedRequest{errors.New("invalid service request")}
		}
		body = bytes.NewReader(payload)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil || httpReq.URL.Hostname() == "" || (httpReq.URL.Scheme != "http" && httpReq.URL.Scheme != "https") {
		return rejectedRequest{errors.New("invalid service request")}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	client := *c.httpClient()
	if client.Timeout <= 0 {
		client.Timeout = serviceTimeout
	}
	// A submitted body may already have created a billable job. Disable
	// both replay of its bytes and redirect handling, even without a token.
	httpReq.GetBody = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if c.ServiceAuth != "" {
		target, err := netip.ParseAddrPort(httpReq.URL.Host)
		if err != nil || !target.Addr().IsLoopback() || target.Addr().Zone() != "" || httpReq.URL.User != nil || httpReq.URL.Scheme != "http" {
			return rejectedRequest{errors.New("refusing service credentials outside loopback")}
		}
		httpReq.Header.Set("Authorization", "Bearer "+c.ServiceAuth)
	}
	if err := ctx.Err(); err != nil {
		return rejectedRequest{err}
	}
	// Only the standard transport gives us reliable connection traces.
	// A custom transport may have sent a request without reporting GotConn.
	var dialing, connected atomic.Bool
	standard, ok := http.DefaultTransport.(*http.Transport)
	if ok && (client.Transport == nil || client.Transport == standard) && request != nil {
		trace := &httptrace.ClientTrace{
			ConnectStart: func(_, _ string) { dialing.Store(true) },
			GotConn:      func(httptrace.GotConnInfo) { connected.Store(true) },
		}
		httpReq = httpReq.WithContext(httptrace.WithClientTrace(ctx, trace))
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		safe := serviceTransportError(err)
		var op *net.OpError
		if dialing.Load() && !connected.Load() && errors.As(err, &op) && op.Op == "dial" &&
			!op.Timeout() && !errors.Is(err, context.Canceled) {
			return rejectedRequest{safe}
		}
		return safe
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	if status >= 300 && status < 400 {
		return fmt.Errorf("service redirect refused (HTTP %d)", status)
	}
	if status == http.StatusUnauthorized {
		return rejectedRequest{fmt.Errorf("local service authentication failed (HTTP %d)", status)}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxServiceResponseBytes+1))
	if err != nil {
		return serviceTransportError(err)
	}
	if len(raw) > maxServiceResponseBytes {
		return fmt.Errorf("service response too large (HTTP %d)", status)
	}
	var envelope struct {
		OK    *bool           `json:"ok"`
		Data  json.RawMessage `json:"data"`
		Error *APIError       `json:"error"`
	}
	fields := json.NewDecoder(bytes.NewReader(raw))
	fields.UseNumber()
	decoded := json.Unmarshal(raw, &envelope) == nil && uniqueResponseFields(fields)
	if status < 200 || status >= 300 || (decoded && (envelope.OK == nil || !*envelope.OK)) {
		var code string
		if decoded && envelope.Error != nil {
			code = envelope.Error.Code
		}
		err := fmt.Errorf("%s (HTTP %d)", serviceErrorMessage(code), status)
		// These errors originate before job creation. Do not infer a
		// rejection from an arbitrary proxy status or contradictory body.
		if envelope.OK != nil && !*envelope.OK && len(envelope.Data) == 0 &&
			((status == http.StatusBadRequest && code == "invalid_argument") ||
				(status == http.StatusTooManyRequests && code == "reference_capacity")) {
			return rejectedRequest{err}
		}
		return err
	}
	if !decoded || envelope.Error != nil || json.Unmarshal(envelope.Data, out) != nil || !valid() {
		return fmt.Errorf("invalid service response (HTTP %d)", status)
	}
	return nil
}

func serviceTransportError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	}
	return errors.New("service request failed")
}

// encoding/json merges duplicate fields and can ignore a later null.
// Check names per object, including case aliases, before accepting success.
func uniqueResponseFields(dec *json.Decoder) bool {
	token, err := dec.Token()
	if err != nil {
		return false
	}
	if token != json.Delim('{') && token != json.Delim('[') {
		return true
	}
	seen := make(map[string]bool)
	for dec.More() {
		if token == json.Delim('{') {
			key, err := dec.Token()
			name, ok := key.(string)
			if err != nil || !ok {
				return false
			}
			name = strings.ToUpper(strings.ToLower(name))
			if seen[name] {
				return false
			}
			seen[name] = true
		}
		if !uniqueResponseFields(dec) {
			return false
		}
	}
	_, err = dec.Token()
	return err == nil
}
