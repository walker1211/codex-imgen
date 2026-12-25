package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestServiceDoesNotCloseLegacyOwnersJobs(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "jobs.db")
	old, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	create := func(db *Store, id string) {
		t.Helper()
		if err := db.CreateJob(ctx, Job{JobID: id, Status: "running", EffectiveCount: 1}, []JobImage{{JobID: id, ImageIndex: 1, Status: "running", StartedAt: time.Unix(1, 0)}}); err != nil {
			t.Fatal(err)
		}
		if err := db.StartImageAttempt(ctx, id, 1, 1, time.Unix(1, 0)); err != nil {
			t.Fatal(err)
		}
	}
	create(old, "legacy")
	modern, err := OpenService(path)
	if err != nil {
		t.Fatal(err)
	}
	defer modern.Close()
	if err := modern.ReconcileInterruptedJobs(ctx, time.Now(), 0, nil); err != nil {
		t.Fatal(err)
	}
	j, _, err := old.GetJob(ctx, "legacy")
	if err != nil || j.Status != "running" {
		t.Fatal("new service closed a live legacy request")
	}

	if err := modern.PrepareService(ctx, false); err != ErrLegacyJobs {
		t.Fatalf("unattended startup: %v", err)
	}
	if err := modern.CancelJob(ctx, "legacy"); err != ErrLegacyJobs {
		t.Fatalf("unowned cancel: %v", err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	if err := modern.PrepareService(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := modern.PrepareService(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := modern.ReconcileInterruptedJobs(ctx, time.Now(), 0, nil); err != nil {
		t.Fatal(err)
	}
	j, _, err = modern.GetJob(ctx, "legacy")
	if err != nil || j.Status != "failed" {
		t.Fatal("explicitly adopted job not closed")
	}
	attempts, err := modern.ListImageAttempts(ctx, "legacy")
	if err != nil || len(attempts) != 1 || attempts[0].Status != "failed" {
		t.Fatal("replayed or retained a stale attempt")
	}
	create(modern, "managed")
	if err := modern.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := OpenService(path)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if err := next.PrepareService(ctx, false); err != nil {
		t.Fatal("normal restart required manual adoption")
	}
	if err := next.ReconcileInterruptedJobs(ctx, time.Now(), 0, nil); err != nil {
		t.Fatal(err)
	}
	j, _, err = next.GetJob(ctx, "managed")
	if err != nil || j.Status != "failed" {
		t.Fatal("normal service restart did not recover")
	}
}
