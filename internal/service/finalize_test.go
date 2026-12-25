package service

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/walker1211/codex-imgen/internal/api"
	"github.com/walker1211/codex-imgen/internal/store"
)

type failFinalUpdates struct {
	*store.Store
	writes  int
	blocked chan struct{}
}

func (s *failFinalUpdates) UpdateJobStatus(ctx context.Context, id, status string) error {
	if status == "completed" {
		s.writes++
		if s.blocked != nil {
			if s.writes == 1 {
				close(s.blocked)
			}
			return errors.New("persistent write failure")
		}
		if s.writes <= 4 {
			return errors.New("transient write failure")
		}
	}
	return s.Store.UpdateJobStatus(ctx, id, status)
}

func TestFinalizeRetriesStorageOnlyWithoutMaintenance(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st := &failFinalUpdates{Store: db}
	gen := &fakeGenerator{}
	pub := &capturePublisher{}
	svc := Service{Store: st, Generator: gen, Publisher: pub, MaxAttempts: 1}
	job, err := svc.CreateJob(api.CreateJobRequest{Prompt: "fixture", Count: 1})
	if err != nil {
		t.Fatal(err)
	}
	waitForInactiveJob(t, &svc, job.JobID)
	j, err := svc.GetJob(job.JobID)
	if err != nil || j.Status != "completed" || j.Completed != 1 || st.writes != 5 || gen.calls != 1 || countEvents(pub.Events(), "job.completed") != 1 {
		t.Fatal("lost final state or repeated generation/notification")
	}
	if err := svc.CancelJob(job.JobID); !errors.Is(err, api.ErrJobFinished) {
		t.Fatal("terminal job was cancellable")
	}
}

func TestRejectBlankImageBeforeCreatingJob(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := Service{Store: db}
	if _, err := svc.CreateJob(api.CreateJobRequest{Prompt: "edit", Images: []string{"  "}}); err == nil {
		t.Fatal("empty reference became text-to-image")
	}
	if jobs, err := svc.ListJobs(1); err != nil || len(jobs) != 0 {
		t.Fatal("accepted invalid edit")
	}
}

func TestCancelDuringRestartLeaseChecksOutputAndHidesEvidence(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "restart.db")
	old, err := store.OpenService(path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	now := time.Now()
	job := store.Job{JobID: "restart", Status: "running", EffectiveCount: 2}
	if err := old.CreateJob(ctx, job, []store.JobImage{
		{JobID: job.JobID, ImageIndex: 1, Status: "done", Path: "relative.png", URI: "stale"},
		{JobID: job.JobID, ImageIndex: 2, Status: "running", StartedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.OpenService(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	gen := &fakeGenerator{}
	svc := Service{Store: db, Generator: gen}
	if err := db.ReconcileInterruptedJobs(ctx, now, time.Minute, svc.Active); err != nil {
		t.Fatal(err)
	}
	if j, err := svc.GetJob(job.JobID); err != nil || j.Status != "running" {
		t.Fatal("lease ignored")
	}
	if err := svc.CancelJob(job.JobID); err != nil {
		t.Fatal(err)
	}
	j, err := svc.GetJob(job.JobID)
	if err != nil || j.Status != "cancelled" || j.Completed != 0 || j.Failed != 2 || j.Images[0].Path != "" || j.Images[0].URI != "" || gen.calls != 0 {
		t.Fatal("invalid output delivered or job replayed")
	}
	_, images, err := db.GetJob(ctx, job.JobID)
	if err != nil || images[0].Path != "relative.png" {
		t.Fatal("lost original evidence")
	}
}

func TestClosingStoreStopsFinalizationBackoff(t *testing.T) {
	db, err := store.OpenService(filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st := &failFinalUpdates{Store: db, blocked: make(chan struct{})}
	gen := &fakeGenerator{}
	svc := Service{Store: st, Generator: gen}
	job, err := svc.CreateJob(api.CreateJobRequest{Prompt: "fixture", Count: 1})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-st.blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("finalization did not start")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	waitForInactiveJob(t, &svc, job.JobID)
	if gen.calls != 1 {
		t.Fatal("generation repeated while closing database")
	}
}
