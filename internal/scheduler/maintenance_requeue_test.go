package scheduler

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/walker1211/codex-imgen/internal/store"
)

func TestRestartClosesInterruptedJobsWithoutReplay(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "jobs.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := os.Create(filepath.Join(t.TempDir(), "kept.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(saved, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if err := saved.Close(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"orphan", "live"} {
		job := store.Job{JobID: id, Status: "running", EffectiveCount: 3}
		images := []store.JobImage{{JobID: id, ImageIndex: 1, Status: "done", Path: saved.Name()}, {JobID: id, ImageIndex: 2, Status: "running", StartedAt: time.Unix(100, 0)}, {JobID: id, ImageIndex: 3, Status: "queued"}}
		if err := db.CreateJob(ctx, job, images); err != nil {
			t.Fatal(err)
		}
		if err := db.StartImageAttempt(ctx, id, 2, 1, time.Unix(100, 0)); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.CreateJob(ctx, store.Job{JobID: "old", Status: "queued", EffectiveCount: 1}, []store.JobImage{{JobID: "old", ImageIndex: 1, Status: "queued", LastError: "timeout"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m := Maintenance{Store: db, Now: func() time.Time { return time.Unix(123, 0) }, LeaseTimeout: time.Second, Active: func(id string) bool { return id == "live" }}
	for range 2 {
		if err := m.RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	job, images, err := db.GetJob(ctx, "orphan")
	if err != nil || job.Status != "partial_success" || images[0].Path != saved.Name() || images[0].Status != "done" || images[1].Status != "failed" || images[2].Status != "failed" {
		t.Fatal("interrupted job not finalized")
	}
	attempts, err := db.ListImageAttempts(ctx, "orphan")
	if err != nil || len(attempts) != 1 || attempts[0].Status != "failed" || attempts[0].LastError != "interrupted" || attempts[0].FinishedAt.IsZero() {
		t.Fatal("attempt replayed or left running")
	}
	if j, _, err := db.GetJob(ctx, "old"); err != nil || j.Status != "failed" {
		t.Fatal("old queued job was stranded")
	}
	if j, images, err := db.GetJob(ctx, "live"); err != nil || j.Status != "running" || images[1].Status != "running" || images[2].Status != "queued" {
		t.Fatal("active workers interrupted")
	}
}
