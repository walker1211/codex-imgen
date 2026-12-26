package service

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/walker1211/codex-imgen/internal/api"
	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/files"
	"github.com/walker1211/codex-imgen/internal/result"
	"github.com/walker1211/codex-imgen/internal/store"
)

type pausedStart struct {
	*store.Store
	entered, resume chan struct{}
	mode            string
	launched        bool
	readFailures    atomic.Int32
}

func (s *pausedStart) RecordImageAttemptPhase(ctx context.Context, id string, index, attempt int, phase string, when time.Time, elapsed int64, detail string) error {
	if phase == "process.started" {
		s.launched = true
	}
	if phase == "process.starting" {
		close(s.entered)
		<-s.resume
	}
	return s.Store.RecordImageAttemptPhase(ctx, id, index, attempt, phase, when, elapsed, detail)
}

func (s *pausedStart) CancelJob(ctx context.Context, id string) error {
	if s.mode == "before-commit" || s.mode == "before-commit-unavailable" {
		if s.mode == "before-commit-unavailable" {
			s.readFailures.Store(100)
		}
		return errors.New("cancel transaction not committed")
	}
	err := s.Store.CancelJob(ctx, id)
	if err == nil && strings.HasPrefix(s.mode, "lost-ack") {
		if s.mode == "lost-ack-read" {
			s.readFailures.Store(1)
		}
		if s.mode == "lost-ack-unavailable" {
			s.readFailures.Store(100)
		}
		return errors.New("lost cancel acknowledgement")
	}
	return err
}

func (s *pausedStart) GetJob(ctx context.Context, id string) (store.Job, []store.JobImage, error) {
	if s.readFailures.Add(-1) >= 0 {
		return store.Job{}, nil, errors.New("read temporarily unavailable")
	}
	return s.Store.GetJob(ctx, id)
}

func TestCancelAfterAdmissionBeforeProcessStart(t *testing.T) {
	for _, mode := range []string{"cancel", "lost-ack", "lost-ack-read", "lost-ack-unavailable", "before-commit", "before-commit-unavailable", "close"} {
		t.Run(mode, func(t *testing.T) { testPausedAdmission(t, mode) })
	}
}
func testPausedAdmission(t *testing.T, mode string) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	d := t.TempDir()
	db, err := store.OpenService(filepath.Join(d, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	pause := &pausedStart{Store: db, entered: make(chan struct{}), resume: make(chan struct{}), mode: mode}
	release := sync.OnceFunc(func() { close(pause.resume) })
	defer release()
	fake := filepath.Join(d, "fake")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho ran > \"$CODEX_HOME/ran\"\nexit 9\n"), 0700); err != nil {
		t.Fatal(err)
	}
	gen := backend.NewQueuedGenerator(backend.BuiltinCodex{CodexHome: d, Command: fake}, 1)
	pub := &capturePublisher{}
	svc := Service{Store: pause, Generator: gen, MaxAttempts: 3, Publisher: pub}
	job, err := svc.CreateJob(api.CreateJobRequest{Prompt: "fixture", Count: 2, Concurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-pause.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("no launch attempt")
	}
	done := make(chan error, 1)
	go func() {
		if mode == "close" {
			done <- db.Close()
			return
		}
		done <- svc.CancelJob(job.JobID)
	}()
	select {
	case err := <-done:
		if (err != nil) != (mode == "lost-ack-unavailable" || strings.HasPrefix(mode, "before-commit")) {
			t.Fatalf("unexpected cancellation result: %v", err)
		}
		// Storage need not be available when the worker exits either.
		if strings.HasSuffix(mode, "-unavailable") {
			pause.readFailures.Store(2)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation blocked on phase recorder")
	}
	release()
	waitForInactiveJob(t, &svc, job.JobID)
	if pause.launched {
		t.Fatal("launched after cancellation or shutdown")
	}
	if mode == "close" {
		return
	}
	phases, err := db.ListImageAttemptPhases(t.Context(), job.JobID)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range phases {
		if p.Phase == "process.started" {
			t.Fatal("process launched after cancellation returned")
		}
	}
	if _, err := os.Stat(filepath.Join(d, "ran")); !os.IsNotExist(err) {
		t.Fatal("child ran")
	}
	j, err := svc.GetJob(job.JobID)
	if err != nil || j.Status != "cancelled" || j.Completed != 0 || j.Failed != 2 {
		t.Fatal("cancellation did not win")
	}
	for _, item := range j.Images {
		if item.Status != "cancelled" {
			t.Fatal("running or queued image left behind")
		}
	}
	attempts, err := db.ListImageAttempts(t.Context(), job.JobID)
	if err != nil || len(attempts) != 1 || attempts[0].Status != "cancelled" {
		t.Fatal("missing cancellation or unexpected launch attempt")
	}
	if err := svc.CancelJob(job.JobID); err != nil || countEvents(pub.Events(), "job.cancelled") != 1 {
		t.Fatal("cancellation event missing or duplicated")
	}
}

type interruptedWrite struct {
	*store.Store
	mode                string
	starts, finishes    int
	afterCommit, resume chan struct{}
}

func (s *interruptedWrite) UpdateJobStatus(ctx context.Context, id, status string) error {
	if status == "running" {
		s.starts++
		if s.starts == 1 && s.mode == "start" {
			return errors.New("transient start")
		}
	}
	err := s.Store.UpdateJobStatus(ctx, id, status)
	if err == nil && status == "completed" && s.mode == "parent-ack" {
		return errors.New("lost parent acknowledgement")
	}
	return err
}
func (s *interruptedWrite) FinishImageAttempt(ctx context.Context, id string, index, attempt int, status string, when time.Time, path, uri, reason, stdout, stderr string, usage *store.UsageReceipt) error {
	s.finishes++
	if s.mode == "save" && s.finishes <= 4 {
		return errors.New("transient save")
	}
	if s.finishes == 1 && (s.mode == "replaced" || s.afterCommit != nil) {
		if s.afterCommit != nil {
			if err := s.Store.FinishImageAttempt(ctx, id, index, attempt, status, when, path, uri, reason, stdout, stderr, usage); err != nil {
				return err
			}
		}
		if s.mode != "cancel-intact" {
			var other bytes.Buffer
			if err := png.Encode(&other, image.NewGray(image.Rect(0, 0, 3, 1))); err != nil {
				return err
			}
			if err := os.WriteFile(path, other.Bytes(), 0600); err != nil {
				return err
			}
		}
		if s.afterCommit != nil {
			close(s.afterCommit)
			select {
			case <-s.resume:
			case <-s.Store.Lifetime().Done():
				return context.Canceled
			}
			if s.mode != "ack-replaced" {
				return nil
			}
		}
		return errors.New("transient save with replacement")
	}
	if s.mode == "missing" {
		return store.ErrNotFound
	}
	err := s.Store.FinishImageAttempt(ctx, id, index, attempt, status, when, path, uri, reason, stdout, stderr, usage)
	if err == nil && s.mode == "ambiguous" {
		return errors.New("lost commit acknowledgement")
	}
	return err
}

func TestStorageRetriesDoNotReplayPaidGeneration(t *testing.T) {
	for _, mode := range []string{"start", "save", "ambiguous", "missing", "parent-ack", "replaced"} {
		t.Run(mode, func(t *testing.T) {
			db, err := store.OpenService(filepath.Join(t.TempDir(), "test.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			st := &interruptedWrite{Store: db, mode: mode}
			var raw bytes.Buffer
			if err := png.Encode(&raw, image.NewGray(image.Rect(0, 0, 2, 1))); err != nil {
				t.Fatal(err)
			}
			gen := backend.BuiltinCodex{CodexHome: t.TempDir(), DeliveryDir: t.TempDir(), CleanupSourceThreadDir: true, DeliveryMaxFiles: 1, Runner: inputRunner{data: raw.Bytes()}}
			pub := &capturePublisher{}
			svc := Service{Store: st, Generator: backend.NewQueuedGenerator(gen, 1), Publisher: pub, MaxAttempts: 3}
			j, err := svc.CreateJob(api.CreateJobRequest{Prompt: "fixture", Count: 1})
			if err != nil {
				t.Fatal(err)
			}
			waitForInactiveJob(t, &svc, j.JobID)
			job, err := svc.GetJob(j.JobID)
			if err != nil {
				t.Fatal(err)
			}
			ats, err := db.ListImageAttempts(t.Context(), j.JobID)
			if err != nil || len(ats) != 1 || countEvents(pub.Events(), "job.started") != 1 {
				t.Fatal("duplicate generation")
			}
			paths, err := filepath.Glob(filepath.Join(gen.DeliveryDir, "*.png"))
			if mode == "replaced" {
				if job.Status != "failed" || job.Completed != 0 || len(paths) != 1 || files.ValidImageFile(paths[0]) || countEvents(pub.Events(), "image.completed") != 0 {
					t.Fatal("published replaced data")
				}
				return
			}
			if err != nil || len(paths) != 1 || !files.ValidImageFile(paths[0]) {
				t.Fatal("unexpected delivery")
			}
			if mode == "missing" {
				if job.Status != "failed" || job.Completed != 0 {
					t.Fatal("permanent error claimed success")
				}
				if _, err := gen.Generate(t.Context(), backend.GenerateRequest{Prompt: "later"}); err != nil {
					t.Fatal(err)
				}
				if !files.ValidImageFile(paths[0]) {
					t.Fatal("unreported file pruned")
				}
				return
			}
			if job.Status != "completed" || job.Completed != 1 || !files.ValidImageFile(job.Images[0].Path) || ats[0].Status != "done" || countEvents(pub.Events(), "image.completed") != 1 || countEvents(pub.Events(), "job.completed") != 1 {
				t.Fatal("missing or duplicate result")
			}
			if mode == "save" && st.finishes != 5 || mode == "ambiguous" && st.finishes != 1 || mode == "start" && st.starts != 2 {
				t.Fatal("wrong database retry count")
			}
		})
	}
}

func TestHTTPQueueRejectsExcessPinnedInputsBeforeAdmission(t *testing.T) {
	d := t.TempDir()
	db, err := store.OpenService(filepath.Join(d, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	names := make([]string, 129)
	for i := range names {
		f, err := os.CreateTemp(d, "ref-*.png")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		names[i] = filepath.Base(f.Name())
	}
	svc := Service{Store: db, Generator: backend.NewQueuedGenerator(backend.BuiltinCodex{Runner: inputRunner{}}, 1), ImageInputDir: d}
	handler := api.NewServer(&svc)
	for range 2 {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(`{"prompt":"test","images":["`+strings.Join(names, `","`)+`"]}`)))
		if w.Code != 429 || !strings.Contains(w.Body.String(), "reference_capacity") {
			t.Fatal("capacity error not mapped")
		}
	}
	if jobs, err := db.ListJobs(t.Context(), 10); err != nil || len(jobs) != 0 {
		t.Fatal("unexpected dispatch")
	}
	ctx, release := backend.WithDeliveryBatch(t.Context())
	defer release()
	if err := backend.ProtectBatchInputs(ctx, svc.Generator, []string{filepath.Join(d, names[0])}); err != nil {
		t.Fatal("capacity not released")
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/jobs/missing", nil))
	if w.Code != 404 {
		t.Fatal("missing job must report 404")
	}
}

// Fail before the cancellation transaction, then drop the acknowledgement of
// the eventual worker-side commit. No maintenance loop runs in this fixture.
type failedCancellation struct {
	*store.Store
	starting chan struct{}
	writes   int
}

func (s *failedCancellation) CancelJob(context.Context, string) error {
	return errors.New("cancellation unavailable")
}

func (s *failedCancellation) UpdateJobStatus(ctx context.Context, id, status string) error {
	if status == "running" && s.starting != nil {
		close(s.starting)
		<-ctx.Done()
		return ctx.Err()
	}
	if status != "cancelled" {
		return s.Store.UpdateJobStatus(ctx, id, status)
	}
	s.writes++
	if s.writes < 3 {
		return errors.New("transient storage failure")
	}
	if err := s.Store.UpdateJobStatus(ctx, id, status); err != nil {
		return err
	}
	return errors.New("lost acknowledgement")
}

func TestFailedCancellationClosesQueuedAndPartialJobs(t *testing.T) {
	for _, mode := range []string{"queued", "partial"} {
		t.Run(mode, func(t *testing.T) {
			db, err := store.OpenService(filepath.Join(t.TempDir(), "jobs.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			st := &failedCancellation{Store: db}
			if mode == "queued" {
				st.starting = make(chan struct{})
			}
			gen := newBlockingServiceQueueTestGenerator(4)
			pub := &capturePublisher{}
			svc := Service{Store: st, Generator: gen, Publisher: pub}
			job, err := svc.CreateJob(api.CreateJobRequest{Prompt: "fixture", Count: 4, Concurrency: 1})
			if err != nil {
				t.Fatal(err)
			}
			wantDone, wantAttempts := 0, 0
			if mode == "queued" {
				select {
				case <-st.starting:
				case <-time.After(2 * time.Second):
					t.Fatal("startup not reached")
				}
			} else {
				waitForServiceQueueTestEntry(t, gen.entered)
				gen.release <- struct{}{}
				waitForServiceQueueTestEntry(t, gen.entered)
				wantDone, wantAttempts = 1, 2
			}
			if err := svc.CancelJob(job.JobID); err == nil {
				t.Fatal("claimed success before commit")
			}
			waitForInactiveJob(t, &svc, job.JobID)
			got, err := svc.GetJob(job.JobID)
			if err != nil || got.Status != "cancelled" || got.Completed != wantDone || got.Failed != 4-wantDone || len(got.Images) != 4 {
				t.Fatal("incomplete parent state")
			}
			for i, img := range got.Images {
				if i < wantDone && (img.Status != "done" || img.Path == "") || i >= wantDone && img.Status != "cancelled" {
					t.Fatal("lost output or pending child")
				}
			}
			at, err := db.ListImageAttempts(t.Context(), job.JobID)
			if err != nil || len(at) != wantAttempts || len(gen.entered) != 0 || st.writes != 3 || countEvents(pub.Events(), "job.cancelled") != 1 {
				t.Fatal("unexpected replay, write or event count")
			}
		})
	}
}

// Force cancellation to race the exact database call rather than a generator.
type cancelDuringWrite struct {
	*store.Store
	phase                        string
	entered, committed, readable chan struct{}
}

func (s *cancelDuringWrite) UpdateJobStatus(ctx context.Context, id, status string) error {
	if s.phase == "startup" && status == "running" {
		close(s.entered)
		select {
		case <-s.committed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.Store.UpdateJobStatus(ctx, id, status)
}

func (s *cancelDuringWrite) StartImageRun(ctx context.Context, id string, index int, at time.Time) error {
	if s.phase == "image" {
		close(s.entered)
		<-ctx.Done()
		return ctx.Err()
	}
	return s.Store.StartImageRun(ctx, id, index, at)
}

func (s *cancelDuringWrite) FinishImageAttempt(ctx context.Context, id string, index, attempt int, status string, at time.Time, path, uri, msg, stdout, stderr string, usage *store.UsageReceipt) error {
	if (s.phase == "save" || s.phase == "saved") && status == "done" {
		if s.phase == "saved" {
			if err := s.Store.FinishImageAttempt(ctx, id, index, attempt, status, at, path, uri, msg, stdout, stderr, usage); err != nil {
				return err
			}
		}
		close(s.entered)
		<-ctx.Done()
		return ctx.Err()
	}
	return s.Store.FinishImageAttempt(ctx, id, index, attempt, status, at, path, uri, msg, stdout, stderr, usage)
}

func (s *cancelDuringWrite) CancelJob(ctx context.Context, id string) error {
	if s.phase == "startup" {
		if err := s.Store.CancelJob(ctx, id); err != nil {
			return err
		}
		close(s.committed)
	}
	return errors.New("uncertain cancel")
}

func (s *cancelDuringWrite) GetJob(ctx context.Context, id string) (store.Job, []store.JobImage, error) {
	select {
	case <-s.readable:
		return s.Store.GetJob(ctx, id)
	default:
		return store.Job{}, nil, errors.New("read unavailable")
	}
}

type committedUsageGenerator struct{ fakeGenerator }

func (g *committedUsageGenerator) Generate(ctx context.Context, req backend.GenerateRequest) (backend.GenerateResult, error) {
	generated, err := g.fakeGenerator.Generate(ctx, req)
	generated.Usage = &result.ImageUsage{TotalTokens: 17}
	return generated, err
}

func TestCancellationAcrossStorageBoundaries(t *testing.T) {
	for _, phase := range []string{"startup", "image", "save", "saved"} {
		t.Run(phase, func(t *testing.T) {
			db, err := store.OpenService(filepath.Join(t.TempDir(), "test.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			st := &cancelDuringWrite{db, phase, make(chan struct{}), make(chan struct{}), make(chan struct{})}
			pub := &capturePublisher{}
			gen := &committedUsageGenerator{}
			svc := Service{Store: st, Generator: gen, Publisher: pub}
			job, err := svc.CreateJob(api.CreateJobRequest{Prompt: "fixture", Count: 1})
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-st.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("storage boundary not reached")
			}
			if err := svc.CancelJob(job.JobID); err == nil {
				t.Fatal("unconfirmed cancellation acknowledged")
			}
			close(st.readable)
			waitForInactiveJob(t, &svc, job.JobID)
			got, err := svc.GetJob(job.JobID)
			if phase == "saved" {
				if err != nil || got.Status != "completed" || got.Completed != 1 || gen.calls != 1 ||
					countEvents(pub.Events(), "job.completed") != 1 || countEvents(pub.Events(), "job.cancelled") != 0 ||
					countEvents(pub.Events(), "image.completed") != 1 || countEvents(pub.Events(), "image.cancelled") != 0 {
					t.Fatal("cancellation overrode the last committed result")
				}
				phases, err := db.ListImageAttemptPhases(t.Context(), job.JobID)
				if err != nil || len(phases) != 1 || phases[0].Phase != store.UsagePhase || !strings.Contains(phases[0].Detail, `"total_tokens":17`) {
					t.Fatal("missing usage for committed image")
				}
				return
			}
			if err != nil || got.Status != "cancelled" || len(got.Images) != 1 || got.Images[0].Status != "cancelled" {
				t.Fatal("interrupted write treated as failure")
			}
			want := 0
			if phase == "save" {
				want = 1
			}
			attempts, err := db.ListImageAttempts(t.Context(), job.JobID)
			if err != nil || len(attempts) != want || gen.calls != want || want == 1 && attempts[0].Status != "cancelled" {
				t.Fatal("unexpected dispatch or stale attempt")
			}
			if countEvents(pub.Events(), "job.cancelled") != 1 || countEvents(pub.Events(), "job.failed") != 0 {
				t.Fatal("missing or incorrect terminal event")
			}
		})
	}
}
