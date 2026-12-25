package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/walker1211/codex-imgen/internal/api"
	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/codex"
	"github.com/walker1211/codex-imgen/internal/store"
)

type inputRunner struct {
	data             []byte
	started, release chan struct{}
}

func (r inputRunner) Run(ctx context.Context, req codex.Request) (codex.RunResult, error) {
	thread := req.Args[len(req.Args)-1]
	switch thread {
	case "holder":
		close(r.started)
		select {
		case <-r.release:
		case <-ctx.Done():
			return codex.RunResult{}, ctx.Err()
		}
	case "reader":
		for i, arg := range req.Args {
			if arg == "--image" {
				got, err := os.ReadFile(req.Args[i+1])
				if err != nil || !bytes.Equal(got, r.data) {
					return codex.RunResult{}, errors.New("reference missing")
				}
			}
		}
	}
	dir := filepath.Join(req.CodexHome, "generated_images", thread)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return codex.RunResult{}, err
	}
	if err := os.WriteFile(filepath.Join(dir, "out.png"), r.data, 0600); err != nil {
		return codex.RunResult{}, err
	}
	return codex.RunResult{Stdout: fmt.Sprintf(`{"type":"thread.started","thread_id":"%s"}`, thread)}, nil
}

func TestHTTPJobProtectsReferenceWhileQueued(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	r := inputRunner{raw.Bytes(), make(chan struct{}), make(chan struct{})}
	release := sync.OnceFunc(func() { close(r.release) })
	defer release()
	b := backend.BuiltinCodex{CodexHome: t.TempDir(), Runner: r, DeliveryDir: t.TempDir(), DeliveryMaxFiles: 1}
	old, err := b.Generate(t.Context(), backend.GenerateRequest{Prompt: "old"})
	if err != nil {
		t.Fatal(err)
	}
	q := backend.NewQueuedGenerator(b, 1)
	svc := &Service{Store: db, Generator: q, ImageInputDir: b.DeliveryDir, MaxAttempts: 1}
	done := make(chan error, 1)
	go func() { _, err := q.Generate(t.Context(), backend.GenerateRequest{Prompt: "holder"}); done <- err }()
	select {
	case <-r.started:
	case <-time.After(2 * time.Second):
		t.Fatal("queue not occupied")
	}
	body := fmt.Sprintf(`{"prompt":"reader","images":[%q]}`, filepath.Base(old.Path))
	w := httptest.NewRecorder()
	api.NewServer(svc).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(body)))
	jobs, err := db.ListJobs(t.Context(), 1)
	if err != nil || w.Code != 200 || len(jobs) != 1 {
		t.Fatal("not accepted")
	}
	id := jobs[0].JobID
	waitForImageAttempts(t, db, id, func(a []store.JobImageAttempt) bool { return len(a) == 1 && a[0].Status == "running" })
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	waitForInactiveJob(t, svc, id)
	got, err := svc.GetJob(id)
	if err != nil || got.Completed != 1 {
		t.Fatal("queued task lost its input")
	}
	if _, err := os.Stat(old.Path); err != nil {
		t.Fatal("old image pruned during job")
	}
	if _, err := b.Generate(t.Context(), backend.GenerateRequest{Prompt: "later"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old.Path); !os.IsNotExist(err) {
		t.Fatal("reference not released")
	}
}

func TestHTTPBadReferenceRejectedBeforeQueue(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := &Service{Store: db, Generator: backend.NewQueuedGenerator(backend.BuiltinCodex{Runner: inputRunner{}}, 1), ImageInputDir: t.TempDir()}
	w := httptest.NewRecorder()
	api.NewServer(svc).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(`{"prompt":"reader","images":["."]}`)))
	if jobs, err := db.ListJobs(t.Context(), 1); err != nil || w.Code != 400 || len(jobs) != 0 {
		t.Fatal("expected HTTP 400 without dispatch")
	}
}

type unknownExitRunner struct{ calls int }

func (r *unknownExitRunner) Run(context.Context, codex.Request) (codex.RunResult, error) {
	r.calls++
	return codex.RunResult{}, errors.New("exit after possible submission")
}

func TestQueuedServiceNeverReplaysUnknownExit(t *testing.T) {
	db, err := store.OpenService(filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := &unknownExitRunner{}
	gen := backend.NewQueuedGenerator(backend.BuiltinCodex{CodexHome: t.TempDir(), Runner: r}, 1)
	svc := Service{Store: db, Generator: gen, MaxAttempts: 3, RetryDelays: []time.Duration{time.Millisecond}}
	job, err := svc.CreateJob(api.CreateJobRequest{Prompt: "fixture", Count: 1})
	if err != nil {
		t.Fatal(err)
	}
	waitForInactiveJob(t, &svc, job.JobID)
	if err := db.ReconcileInterruptedJobs(t.Context(), time.Now(), 0, svc.Active); err != nil {
		t.Fatal(err)
	}
	attempts, err := db.ListImageAttempts(t.Context(), job.JobID)
	if err != nil || r.calls != 1 || len(attempts) != 1 || attempts[0].Status != "failed" {
		t.Fatal("ambiguous exit replayed or left pending")
	}
}
