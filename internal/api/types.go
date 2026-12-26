package api

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/walker1211/codex-imgen/internal/result"
)

type CreateJobRequest struct {
	Prompt      string   `json:"prompt"`
	Images      []string `json:"images,omitempty"`
	Count       int      `json:"count,omitempty"`
	Concurrency int      `json:"concurrency"`
}

type RealtimeStartRequest struct {
	Type            string         `json:"type"`
	ClientRequestID string         `json:"client_request_id"`
	Items           []RealtimeItem `json:"items"`
	MaxConcurrency  int            `json:"max_concurrency"`
	TimeoutMS       int            `json:"timeout_ms"`
}

type RealtimeItem struct {
	ID     string   `json:"id"`
	Prompt string   `json:"prompt"`
	Images []string `json:"images,omitempty"`
	Count  int      `json:"count,omitempty"`
}

// A Go request's zero value omits count. On the wire, only omission
// defaults to one. Validate each occurrence, including explicit null.
type requestCount int

// Existing Go clients send zero to select the configured default.
type requestConcurrency int

func (c *requestConcurrency) UnmarshalJSON(data []byte) error {
	var n int
	if string(data) == "null" || json.Unmarshal(data, &n) != nil || n < 0 {
		return errors.New("invalid concurrency")
	}
	*c = requestConcurrency(n)
	return nil
}

var errInvalidCount = errors.New("count must be a positive integer")
var errInvalidImages = errors.New("images must be an array of non-empty paths")
var errInvalidPrompt = errors.New("prompt is required")

// Validate every occurrence before adding the backend's prompt prefix.
// Decoding null directly into an existing string would retain its old value.
type requestPrompt string

func (p *requestPrompt) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil || strings.TrimSpace(value) == "" {
		return errInvalidPrompt
	}
	*p = requestPrompt(value)
	return nil
}

type requestImages []string

func (imgs *requestImages) UnmarshalJSON(data []byte) error {
	var paths []string
	if err := json.Unmarshal(data, &paths); err != nil || paths == nil {
		return errInvalidImages
	}
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			return errInvalidImages
		}
	}
	*imgs = paths
	return nil
}

func requestDecodeMessage(err error) string {
	if errors.Is(err, errInvalidPrompt) {
		return errInvalidPrompt.Error()
	}
	if errors.Is(err, errInvalidCount) {
		return errInvalidCount.Error()
	}
	if errors.Is(err, errInvalidImages) {
		return errInvalidImages.Error()
	}
	return "invalid request body"
}

func (c *requestCount) UnmarshalJSON(data []byte) error {
	var n int
	if err := json.Unmarshal(data, &n); err != nil || n < 1 {
		return errInvalidCount
	}
	*c = requestCount(n)
	return nil
}

func (req *CreateJobRequest) UnmarshalJSON(data []byte) error {
	type job CreateJobRequest
	wire := struct {
		*job
		Prompt      requestPrompt      `json:"prompt"`
		Count       requestCount       `json:"count"`
		Concurrency requestConcurrency `json:"concurrency"`
		Images      requestImages      `json:"images"`
	}{job: (*job)(req), Count: 1}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if wire.Prompt == "" {
		return errInvalidPrompt
	}
	req.Prompt = string(wire.Prompt)
	req.Count = int(wire.Count)
	req.Concurrency = int(wire.Concurrency)
	req.Images = wire.Images
	return nil
}

func (req *RealtimeStartRequest) UnmarshalJSON(data []byte) error {
	type start RealtimeStartRequest
	wire := struct {
		*start
		MaxConcurrency requestConcurrency `json:"max_concurrency"`
	}{start: (*start)(req)}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	req.MaxConcurrency = int(wire.MaxConcurrency)
	return nil
}

func (item *RealtimeItem) UnmarshalJSON(data []byte) error {
	type entry RealtimeItem
	wire := &struct {
		*entry
		Prompt requestPrompt `json:"prompt"`
		Count  requestCount  `json:"count"`
		Images requestImages `json:"images"`
	}{entry: (*entry)(item), Count: 1}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if wire == nil {
		return errors.New("realtime item required")
	}
	if wire.Prompt == "" {
		return errInvalidPrompt
	}
	item.Prompt = string(wire.Prompt)
	item.Count = int(wire.Count)
	item.Images = wire.Images
	return nil
}

type RealtimeEvent struct {
	Usage           *result.ImageUsage `json:"usage,omitempty"`
	Type            string             `json:"type"`
	SessionID       string             `json:"session_id,omitempty"`
	ClientRequestID string             `json:"client_request_id,omitempty"`
	ItemID          string             `json:"item_id,omitempty"`
	Index           int                `json:"index,omitempty"`
	Path            string             `json:"path,omitempty"`
	URI             string             `json:"uri,omitempty"`
	MIME            string             `json:"mime,omitempty"`
	Error           string             `json:"error,omitempty"`
	Retryable       bool               `json:"retryable,omitempty"`
	TotalItems      int                `json:"total_items,omitempty"`
	MaxConcurrency  int                `json:"max_concurrency,omitempty"`
	Completed       int                `json:"completed,omitempty"`
	Failed          int                `json:"failed,omitempty"`
}

type CreateJobResult struct {
	JobID  string `json:"job_id"`
	Status string `json:"status"`
}

type JobImage struct {
	Usage  *result.ImageUsage `json:"usage,omitempty"`
	Index  int                `json:"index"`
	Status string             `json:"status"`
	Path   string             `json:"path,omitempty"`
	URI    string             `json:"uri,omitempty"`
}

type JobStatus struct {
	JobID     string     `json:"job_id"`
	Status    string     `json:"status"`
	Count     int        `json:"count"`
	Completed int        `json:"completed"`
	Failed    int        `json:"failed"`
	Images    []JobImage `json:"images,omitempty"`
}

type JobSummary struct {
	JobID     string `json:"job_id"`
	Status    string `json:"status"`
	Count     int    `json:"count"`
	Completed int    `json:"completed"`
	Failed    int    `json:"failed"`
}

type APIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type Envelope struct {
	OK    bool      `json:"ok"`
	Data  any       `json:"data,omitempty"`
	Error *APIError `json:"error,omitempty"`
}
