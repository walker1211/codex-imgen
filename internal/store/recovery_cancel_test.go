package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCancelInterruptedJobValidatesDoneDuringLease(t *testing.T) {
	db := openAttemptTestStore(t)
	ctx := t.Context()
	now := time.Now()
	kept := savedTestImage(t)
	broken := filepath.Join(t.TempDir(), "broken.png")
	if err := os.WriteFile(broken, []byte("not an image"), 0600); err != nil {
		t.Fatal(err)
	}
	rows := []JobImage{
		{JobID: "old", ImageIndex: 1, Status: "done", Path: kept},
		{JobID: "old", ImageIndex: 2, Status: "done", Path: kept + ".missing"},
		{JobID: "old", ImageIndex: 3, Status: "done", Path: broken},
		{JobID: "old", ImageIndex: 4, Status: "running", StartedAt: now},
	}
	if err := db.CreateJob(ctx, Job{JobID: "old", Status: "running", EffectiveCount: len(rows)}, rows); err != nil {
		t.Fatal(err)
	}
	if err := db.ReconcileInterruptedJobs(ctx, now, time.Minute, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.CancelInterruptedJob(ctx, "old"); err != nil {
		t.Fatal(err)
	}
	j, got, err := db.GetJob(ctx, "old")
	if err != nil || j.Status != "cancelled" || len(got) != len(rows) || got[0].Status != "done" || got[0].Path != kept ||
		got[1].Status != "failed" || got[2].Status != "failed" || got[3].Status != "cancelled" {
		t.Fatal("invalid delivery accepted or valid image lost during offline cancellation")
	}
	if err := db.CreateJob(ctx, Job{JobID: "final", Status: "completed", EffectiveCount: 1}, []JobImage{{JobID: "final", ImageIndex: 1, Status: "done", Path: broken}}); err != nil {
		t.Fatal(err)
	}
	if err := db.CancelInterruptedJob(ctx, "final"); err != ErrTerminal {
		t.Fatal("terminal job accepted cancellation")
	}
	j, got, err = db.GetJob(ctx, "final")
	if err != nil || j.Status != "completed" || len(got) != 1 || got[0].Path != broken || got[0].Status != "done" {
		t.Fatal("completed history rewritten")
	}
}

func TestCancelledImageWithLegacySuccess(t *testing.T) {
	for _, mode := range []string{"maintenance", "repeat cancel"} {
		t.Run(mode, func(t *testing.T) {
			db := openAttemptTestStore(t)
			ctx := t.Context()
			valid, stale := savedTestImage(t), savedTestImage(t)
			missing := filepath.Join(t.TempDir(), "missing.png")
			rows := []JobImage{
				{JobID: "old", ImageIndex: 1, Status: "cancelled", LastError: "cancelled"},
				{JobID: "old", ImageIndex: 2, Status: "cancelled"},
				{JobID: "old", ImageIndex: 3, Status: "cancelled"},
			}
			if err := db.CreateJob(ctx, Job{JobID: "old", Status: "cancelled", EffectiveCount: len(rows)}, rows); err != nil {
				t.Fatal(err)
			}
			if _, err := db.db.Exec(`INSERT INTO job_image_attempts(job_id,image_index,attempt,status,path) VALUES
                ('old',1,1,'done',?), ('old',2,1,'done',?), ('old',3,1,'done',?), ('old',3,2,'failed','')`, valid, missing, stale); err != nil {
				t.Fatal(err)
			}
			for i := range 2 {
				if i == 1 {
					// A later file with the same name is not evidence of the original delivery.
					if err := os.Rename(stale, missing); err != nil {
						t.Fatal(err)
					}
				}
				if mode == "maintenance" {
					if err := db.ReconcileInterruptedJobs(ctx, time.Now(), time.Minute, nil); err != nil {
						t.Fatal(err)
					}
				} else if err := db.CancelInterruptedJob(ctx, "old"); err != ErrAlreadyCancelled {
					t.Fatal("unexpected cancellation result")
				}
				job, images, err := db.GetJob(ctx, "old")
				if err != nil || job.Status != "cancelled" || len(images) != 3 || images[0].Status != "done" || images[0].Path != valid ||
					images[1].Status != "cancelled" || images[1].LastError == "" || images[2].Status != "cancelled" {
					t.Fatal("legacy cancellation lost output or restored invalid or superseded attempt")
				}
			}
		})
	}
}

func TestRecoveryNeverResolvesRelativePathAgainstNewWorkingDirectory(t *testing.T) {
	db := openAttemptTestStore(t)
	ctx := t.Context()
	other := savedTestImage(t)
	t.Chdir(filepath.Dir(other))
	relative := filepath.Base(other)
	rows := []JobImage{
		{JobID: "old", ImageIndex: 1, Status: "done", Path: relative, URI: "old"},
		{JobID: "old", ImageIndex: 2, Status: "running"},
	}
	if err := db.CreateJob(ctx, Job{JobID: "old", Status: "running", EffectiveCount: len(rows)}, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec(`INSERT INTO job_image_attempts(job_id,image_index,attempt,status,path) VALUES('old',2,1,'done',?)`, relative); err != nil {
		t.Fatal(err)
	}
	if err := db.ReconcileInterruptedJobs(ctx, time.Now(), 0, nil); err != nil {
		t.Fatal(err)
	}
	j, got, err := db.GetJob(ctx, "old")
	if err != nil || j.Status != "failed" || len(got) != 2 || got[0].Path != relative || got[0].URI != "" {
		t.Fatal("relative path accepted or original evidence lost")
	}
	for _, row := range got {
		if row.Status != "failed" || row.LastError != "invalid relative output path" {
			t.Fatal("relative path not flagged")
		}
	}
	at, err := db.ListImageAttempts(ctx, "old")
	if err != nil || len(at) != 1 || at[0].Path != relative || at[0].Status != "done" {
		t.Fatal("attempt evidence altered")
	}
}
