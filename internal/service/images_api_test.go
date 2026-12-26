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

func TestImagesAPIDeliveryIdentity(t *testing.T) {
	var raw, replacement bytes.Buffer
	if err := png.Encode(&raw, image.NewGray(image.Rect(0, 0, 2, 1))); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&replacement, image.NewGray(image.Rect(0, 0, 3, 1))); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"save-replaced", "ack-replaced", "committed-replaced", "cancel-intact", "cancel-replaced", "restart-replaced", "lease-replaced", "lease-intact", "restart-intact", "restart-legacy"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": raw.Bytes()}}, "usage": map[string]int{"total_tokens": 23}})
			}))
			defer server.Close()
			dir := t.TempDir()
			gen, err := backend.NewImagesAPI(server.URL, "test", config.ImageOptions{Model: "test"}, dir, "", 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "test.db")
			open := func() *store.Store {
				t.Helper()
				db, err := store.OpenService(path)
				if err != nil {
					t.Fatal(err)
				}
				return db
			}
			db := open()
			defer func() { _ = db.Close() }()
			pub := &capturePublisher{}
			id := "interrupted"
			cancel := strings.HasPrefix(mode, "cancel-")
			if !strings.HasPrefix(mode, "restart-") && !strings.HasPrefix(mode, "lease-") {
				st := &interruptedWrite{Store: db, mode: strings.TrimPrefix(mode, "save-")}
				if mode != "save-replaced" {
					st.afterCommit, st.resume = make(chan struct{}), make(chan struct{})
				}
				svc := Service{Store: st, Generator: gen, Publisher: pub, MaxAttempts: 3}
				count := 1
				if cancel {
					count = 2
				}
				job, err := svc.CreateJob(api.CreateJobRequest{Prompt: "fixture", Count: count, Concurrency: 1})
				if err != nil {
					t.Fatal(err)
				}
				id = job.JobID
				if st.afterCommit != nil {
					select {
					case <-st.afterCommit:
					case <-time.After(3 * time.Second):
						close(st.resume)
						t.Fatal("commit boundary not reached")
					}
					if cancel && svc.CancelJob(id) != nil {
						close(st.resume)
						t.Fatal("cancel failed")
					}
					during, err := svc.GetJob(id)
					close(st.resume)
					if err != nil || len(during.Images) != count || (cancel && (during.Status != "cancelled" || during.Images[1].Status != "cancelled")) {
						t.Fatal("unexpected status before acknowledgement")
					}
					item := during.Images[0]
					if mode == "cancel-intact" {
						if during.Completed != 1 || item.Status != "done" || item.Path == "" || item.Usage == nil || item.Usage.TotalTokens != 23 {
							t.Error("cancellation hid the committed delivery")
						}
					} else if during.Completed != 0 || item.Status == "done" || item.Path != "" || item.URI != "" || item.Usage != nil || (cancel && item.Status != "failed") {
						t.Error("unverified delivery visible before commit acknowledgement")
					}
				}
				waitForInactiveJob(t, &svc, id)
			} else {
				// Simulate a service stop after the receipt committed and before
				// the parent was finalized. Reopen the actual SQLite file.
				now := time.Now()
				rows := []store.JobImage{{JobID: id, ImageIndex: 1, Status: "running", StartedAt: now}}
				if strings.HasPrefix(mode, "lease-") {
					rows = append(rows, store.JobImage{JobID: id, ImageIndex: 2, Status: "running", StartedAt: now})
				}
				if err := db.CreateJob(ctx, store.Job{JobID: id, Status: "running", EffectiveCount: len(rows)}, rows); err != nil {
					t.Fatal(err)
				}
				if err := db.StartImageAttempt(ctx, id, 1, 1, now); err != nil {
					t.Fatal(err)
				}
				got, err := gen.Generate(ctx, backend.GenerateRequest{Prompt: "fixture"})
				if err != nil {
					t.Fatal(err)
				}
				if mode == "restart-legacy" {
					legacy := filepath.Join(dir, "imgen-legacy.png")
					if err := os.Rename(got.Path, legacy); err != nil {
						t.Fatal(err)
					}
					got.Path, got.URI = legacy, ""
				}
				receipt := &store.UsageReceipt{Detail: `{"total_tokens":23}`}
				if err := db.FinishImageAttempt(ctx, id, 1, 1, "done", now, got.Path, got.URI, "", "", "", receipt); err != nil {
					t.Fatal(err)
				}
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
				if strings.HasSuffix(mode, "-replaced") {
					if err := os.WriteFile(got.Path, replacement.Bytes(), 0600); err != nil {
						t.Fatal(err)
					}
				}
				db = open()
				if err := db.ReconcileInterruptedJobs(ctx, now, 30*time.Minute, nil); err != nil {
					t.Fatal(err)
				}
				if len(rows) == 2 {
					during, err := (&Service{Store: db}).GetJob(id)
					if err != nil || during.Status != "running" || len(during.Images) != 2 || during.Images[1].Status != "running" {
						t.Fatal("unexpired lease not preserved")
					}
					item := during.Images[0]
					if mode == "lease-replaced" && (during.Completed != 0 || item.Usage != nil || item.Path != "" || item.URI != "") {
						t.Fatal("replacement visible before lease expiry")
					}
					if mode == "lease-intact" && (during.Completed != 1 || item.Usage == nil || item.Path == "") {
						t.Fatal("valid delivery hidden before lease expiry")
					}
					if err := db.ReconcileInterruptedJobs(ctx, now.Add(time.Hour), 30*time.Minute, nil); err != nil {
						t.Fatal(err)
					}
				}
			}
			status, err := (&Service{Store: db}).GetJob(id)
			if err != nil || calls.Load() != 1 || len(status.Images) != status.Count || status.Count < 1 {
				t.Fatal("expected one image attempt with no replay")
			}
			wantStatus := "completed"
			switch {
			case cancel:
				wantStatus = "cancelled"
			case strings.HasSuffix(mode, "-replaced"):
				wantStatus = "failed"
			case mode == "lease-intact":
				wantStatus = "partial_success"
			}
			if status.Status != wantStatus {
				t.Fatal("wrong final job status")
			}
			item := status.Images[0]
			if strings.HasSuffix(mode, "-replaced") {
				if status.Completed != 0 || item.Status != "failed" || item.Path != "" || item.URI != "" || item.Usage != nil ||
					countEvents(pub.Events(), "image.completed") != 0 || countEvents(pub.Events(), "job.completed") != 0 {
					t.Fatal("replacement presented as the billed result")
				}
				entries, err := os.ReadDir(dir)
				if err != nil || len(entries) != 1 {
					t.Fatal("lost replacement")
				}
				if data, err := os.ReadFile(filepath.Join(dir, entries[0].Name())); err != nil || !bytes.Equal(data, replacement.Bytes()) {
					t.Fatal("changed replacement")
				}
			} else if status.Completed != 1 || item.Path == "" || item.Usage == nil || item.Usage.TotalTokens != 23 {
				t.Fatal("intact delivery or receipt lost")
			}
		})
	}
}
