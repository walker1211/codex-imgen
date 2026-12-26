package service

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/walker1211/codex-imgen/internal/api"
	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/config"
	"github.com/walker1211/codex-imgen/internal/result"
	"github.com/walker1211/codex-imgen/internal/store"
)

type usageGenerator struct{}

func (usageGenerator) Generate(_ context.Context, req backend.GenerateRequest) (backend.GenerateResult, error) {
	return backend.GenerateResult{Path: "generated.png", Usage: &result.ImageUsage{TotalTokens: int64(req.ImageIndex) + 50, InputDetails: &result.TokenDetails{ImageTokens: 42}}}, nil
}

func TestImagesAPIUsageSurvivesJobLookup(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := Service{Store: db, Generator: usageGenerator{}, MaxAttempts: 1}
	created, err := svc.CreateJob(api.CreateJobRequest{Prompt: "boat", Count: 2, Concurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	waitForJobStatus(t, &svc, created.JobID, "completed")
	status, err := (&Service{Store: db}).GetJob(created.JobID)
	if err != nil || len(status.Images) != 2 {
		t.Fatal("missing job")
	}
	for _, item := range status.Images {
		if item.Usage == nil || item.Usage.TotalTokens != int64(item.Index)+50 || item.Usage.InputDetails.ImageTokens != 42 {
			t.Fatal("missing image counters")
		}
	}
}

func TestImagesAPIFailureAndAccountingReceipts(t *testing.T) {
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewGray(image.Rect(0, 0, 2, 1))); err != nil {
		t.Fatal(err)
	}
	cached := &result.CachedTokens{TextTokens: math.MaxInt64, ImageTokens: math.MaxInt64}
	details := &result.TokenDetails{TextTokens: math.MaxInt64, ImageTokens: math.MaxInt64, CachedTokens: math.MaxInt64, CachedDetails: cached}
	full, err := json.Marshal(result.ImageUsage{InputTokens: math.MaxInt64, OutputTokens: math.MaxInt64, TotalTokens: math.MaxInt64, InputDetails: details, OutputDetails: details})
	if err != nil || len(full) <= 500 {
		t.Fatal("expected a receipt larger than the diagnostic limit")
	}
	for _, tc := range []struct{ name, status, usage, want string }{
		{"failed", "failed", `{"total_tokens":9}`, ""},
		{"malformed", "completed", `{"total_tokens":"upstream-private-marker"}`, ""},
		{"partial", "completed", `{"output_tokens":0,"upstream-private-marker":"hidden"}`, `{"output_tokens":0}`},
		{"full", "completed", string(full), string(full)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": raw.Bytes(), "status": tc.status}}, "usage": json.RawMessage(tc.usage)})
			}))
			defer server.Close()
			dir := t.TempDir()
			gen, err := backend.NewImagesAPI(server.URL, "fixture", config.ImageOptions{Model: "test"}, dir, "", 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			pub := &capturePublisher{}
			// Diagnostics are best effort. Accounting must not depend on that write.
			var st JobStore = phaseFailStore{Store: db}
			if tc.name == "partial" {
				st = &interruptedWrite{Store: db, mode: "save"}
			}
			svc := Service{Store: st, Generator: gen, MaxAttempts: 3, Publisher: pub}
			job, err := svc.CreateJob(api.CreateJobRequest{Prompt: "fixture", Count: 1})
			if err != nil {
				t.Fatal(err)
			}
			waitForJobStatus(t, &svc, job.JobID, tc.status)
			waitForInactiveJob(t, &svc, job.JobID)
			got, err := (&Service{Store: db}).GetJob(job.JobID)
			if err != nil || len(got.Images) != 1 || calls.Load() != 1 {
				t.Fatal("bad result or paid replay")
			}
			events := pub.Events()
			files, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if tc.status == "failed" {
				if len(files) != 0 || got.Images[0].Path != "" || got.Images[0].Usage != nil || countEvents(events, "image.completed") != 0 || countEvents(events, "job.completed") != 0 {
					t.Fatal("failure left an image or success receipt")
				}
				return
			}
			data, err := os.ReadFile(got.Images[0].Path)
			if err != nil || !bytes.Equal(data, raw.Bytes()) || len(files) != 1 || countEvents(events, "image.completed") != 1 {
				t.Fatal("unexpected delivery")
			}
			item, err := json.Marshal(got.Images[0])
			if err != nil {
				t.Fatal(err)
			}
			for _, encoded := range [][]byte{item, waitForJobEvent(t, pub, job.JobID, "image.completed").Payload} {
				var fields map[string]json.RawMessage
				if json.Unmarshal(encoded, &fields) != nil || string(fields["usage"]) != tc.want || strings.Contains(string(encoded), "upstream-private-marker") {
					t.Fatal("incorrect stored or published usage")
				}
			}
		})
	}
}
