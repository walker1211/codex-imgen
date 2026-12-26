package store

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecoveryChecksCodexDeliveryDigest(t *testing.T) {
	original, err := os.ReadFile(savedTestImage(t))
	if err != nil {
		t.Fatal(err)
	}
	var replacement bytes.Buffer
	if err := png.Encode(&replacement, image.NewGray(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	writeDelivery := func(data []byte) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), fmt.Sprintf("codex-%s-%s-%x.png", rand.Text(), rand.Text(), sha256.Sum256(original)))
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for _, mode := range []string{"restart", "offline cancel"} {
		t.Run(mode, func(t *testing.T) {
			db := openAttemptTestStore(t)
			ctx := t.Context()
			valid, replaced, legacy := writeDelivery(original), writeDelivery(replacement.Bytes()), writeDelivery(replacement.Bytes())
			rows := []JobImage{
				{JobID: "old", ImageIndex: 1, Status: "done", Path: valid},
				{JobID: "old", ImageIndex: 2, Status: "done", Path: replaced, URI: "stale"},
				{JobID: "old", ImageIndex: 3, Status: "running"},
			}
			if err := db.CreateJob(ctx, Job{JobID: "old", Status: "running", EffectiveCount: len(rows)}, rows); err != nil {
				t.Fatal(err)
			}
			if _, err := db.db.Exec(`INSERT INTO job_image_attempts(job_id,image_index,attempt,status,path) VALUES('old',3,1,'done',?)`, legacy); err != nil {
				t.Fatal(err)
			}
			want := "partial_success"
			if mode == "restart" {
				if err := db.ReconcileInterruptedJobs(ctx, time.Now(), 0, nil); err != nil {
					t.Fatal(err)
				}
			} else {
				want = "cancelled"
				if err := db.CancelInterruptedJob(ctx, "old"); err != nil {
					t.Fatalf("offline cancellation did not reject replaced output: %v", err)
				}
			}
			job, got, err := db.GetJob(ctx, "old")
			if err != nil || job.Status != want || len(got) != 3 || got[0].Status != "done" || got[0].Path != valid {
				t.Fatal("wrong number of verified deliveries")
			}
			for _, row := range got[1:] {
				if row.Status == "done" || row.LastError != "invalid output" || row.Path != "" || row.URI != "" {
					t.Fatal("replaced delivery accepted")
				}
			}
			for _, path := range []string{replaced, legacy} {
				if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, replacement.Bytes()) {
					t.Fatal("replacement was modified or deleted")
				}
			}
		})
	}
}

func TestRecoveryOfFailedImageRequiresLatestUncheckedSuccess(t *testing.T) {
	for _, mode := range []string{"restart", "offline cancel", "live cancel"} {
		t.Run(mode, func(t *testing.T) {
			db := openAttemptTestStore(t)
			ctx := t.Context()
			saved, duplicate, stale := savedTestImage(t), savedTestImage(t), savedTestImage(t)
			rows := []JobImage{
				{JobID: "old", ImageIndex: 1, Status: "failed", LastError: "interrupted"},
				{JobID: "old", ImageIndex: 2, Status: "failed", LastError: "invalid output"},
				{JobID: "old", ImageIndex: 3, Status: "failed", LastError: "invalid relative output path"},
				{JobID: "old", ImageIndex: 4, Status: "failed"},
				{JobID: "old", ImageIndex: 5, Status: "failed"},
				{JobID: "old", ImageIndex: 6, Status: "done", Path: duplicate},
				{JobID: "old", ImageIndex: 7, Status: "queued"},
			}
			status := "running"
			if mode == "restart" {
				status = "queued"
			}
			if err := db.CreateJob(ctx, Job{JobID: "old", Status: status, EffectiveCount: len(rows)}, rows); err != nil {
				t.Fatal(err)
			}
			if _, err := db.db.Exec(`INSERT INTO job_image_attempts(job_id,image_index,attempt,status,path,uri) VALUES
				('old',1,1,'done',?,'saved'),('old',2,1,'done',?,''),('old',3,1,'done',?,''),
				('old',4,1,'done',?,''),('old',4,2,'failed','',''),('old',5,1,'done',?,'')`,
				saved, savedTestImage(t), savedTestImage(t), stale, duplicate); err != nil {
				t.Fatal(err)
			}
			want := "cancelled"
			switch mode {
			case "restart":
				want = "partial_success"
				if err := db.ReconcileInterruptedJobs(ctx, time.Now(), 0, nil); err != nil {
					t.Fatal(err)
				}
			case "offline cancel":
				if err := db.CancelInterruptedJob(ctx, "old"); err != nil {
					t.Fatal(err)
				}
			case "live cancel":
				if err := db.CancelJob(ctx, "old"); err != nil {
					t.Fatal(err)
				}
			}
			job, got, err := db.GetJob(ctx, "old")
			if err != nil || job.Status != want || len(got) != len(rows) || got[5].Status != "done" || got[5].Path != duplicate {
				t.Fatal("parent state or committed result changed")
			}
			if mode == "live cancel" {
				if got[0].Status != "failed" {
					t.Fatal("reopened a live worker's failed image")
				}
			} else if got[0].Status != "done" || got[0].Path != saved || got[0].URI != "saved" || got[0].LastError != "" {
				t.Fatal("latest verified output not restored")
			}
			for _, row := range got[1:5] {
				if row.Status != "failed" || row.Path != "" || row.URI != "" {
					t.Fatal("invalid, superseded or duplicate attempt restored")
				}
			}
		})
	}
}

func TestFailedImageRecoveryChecksParentAndLatestAttemptAtCommit(t *testing.T) {
	db := openAttemptTestStore(t)
	ctx := t.Context()
	path := savedTestImage(t)
	for _, state := range []string{"running", "queued", "completed", "failed", "partial_success", "cancelled", "superseded"} {
		t.Run(state, func(t *testing.T) {
			if err := db.CreateJob(ctx, Job{JobID: state, Status: "running", EffectiveCount: 1},
				[]JobImage{{JobID: state, ImageIndex: 1, Status: "failed"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := db.db.Exec(`INSERT INTO job_image_attempts(job_id,image_index,attempt,status,path) VALUES(?,1,1,'done',?)`, state, path); err != nil {
				t.Fatal(err)
			}
			// Simulate a transition between reading the file and writing the result.
			saved, err := db.interruptedOutputs(ctx, state, true)
			if err != nil || len(saved.restored) != 1 {
				t.Fatal("missing eligible recovery candidate")
			}
			if state == "superseded" {
				if _, err := db.db.Exec(`INSERT INTO job_image_attempts(job_id,image_index,attempt,status) VALUES(?,1,2,'failed')`, state); err != nil {
					t.Fatal(err)
				}
			} else if _, err := db.db.Exec("UPDATE jobs SET status=? WHERE job_id=?", state, state); err != nil {
				t.Fatal(err)
			}
			if state == "running" || state == "queued" {
				if err := db.CancelInterruptedJob(ctx, state); err != ErrTerminal {
					t.Fatal("cancellation won after last valid output")
				}
				job, got, err := db.GetJob(ctx, state)
				if err != nil || job.Status != "completed" || got[0].Status != "done" || got[0].Path != path {
					t.Fatal("completed legacy job not finalized")
				}
				return
			}
			tx, err := db.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if err := restoreOutputs(ctx, tx, state, saved); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			_, got, err := db.GetJob(ctx, state)
			if err != nil || got[0].Status != "failed" || got[0].Path != "" {
				t.Fatal("stale verification overrode a later state")
			}
		})
	}
}

func TestReconcilePendingImagesUnderTerminalParent(t *testing.T) {
	ctx := t.Context()
	for _, status := range []string{"failed", "partial_success", "completed"} {
		t.Run(status, func(t *testing.T) {
			db := openAttemptTestStore(t)
			kept, restored := savedTestImage(t), savedTestImage(t)
			rows := []JobImage{
				{JobID: "old", ImageIndex: 1, Status: "done", Path: kept, URI: "original"},
				{JobID: "old", ImageIndex: 2, Status: "queued"},
				{JobID: "old", ImageIndex: 3, Status: "running"},
				{JobID: "old", ImageIndex: 4, Status: "running"},
				{JobID: "old", ImageIndex: 5, Status: "done", Path: "historical.png"},
			}
			if err := db.CreateJob(ctx, Job{JobID: "old", Status: status, EffectiveCount: len(rows)}, rows); err != nil {
				t.Fatal(err)
			}
			if _, err := db.db.Exec(`INSERT INTO job_image_attempts(job_id,image_index,attempt,status,started_at,path)
				VALUES ('old',3,1,'running',10,''),('old',4,1,'done',10,?)`, restored); err != nil {
				t.Fatal(err)
			}
			for _, ts := range []int64{20, 30} {
				if err := db.ReconcileInterruptedJobs(ctx, time.Unix(ts, 0), time.Minute, nil); err != nil {
					t.Fatal(err)
				}
				j, got, err := db.GetJob(ctx, "old")
				if err != nil || j.Status != status || len(got) != len(rows) {
					t.Fatal("changed terminal job")
				}
				if got[0].Status != "done" || got[0].Path != kept || got[0].URI != "original" || got[4].Status != "done" || got[4].Path != "historical.png" {
					t.Fatal("rewrote completed history")
				}
				if got[1].Status != "failed" || got[2].Status != "failed" || got[3].Status != "done" || got[3].Path != restored {
					t.Fatal("pending image left behind or latest success lost")
				}
				at, err := db.ListImageAttempts(ctx, "old")
				if err != nil || len(at) != 2 || at[0].Status != "failed" || at[0].FinishedAt.Unix() != 20 || at[1].Status != "done" {
					t.Fatal("attempts not closed exactly once")
				}
			}
		})
	}
}

func TestLeasedDeliveryValidationSkipsActiveJobsAndHistory(t *testing.T) {
	db := openAttemptTestStore(t)
	ctx := t.Context()
	now := time.Now()
	missing := filepath.Join(t.TempDir(), fmt.Sprintf("imgen-%s-%x.png", rand.Text(), sha256.Sum256(nil)))
	for _, id := range []string{"active", "offline", "completed"} {
		job := Job{JobID: id, Status: "running", EffectiveCount: 2}
		rows := []JobImage{{JobID: id, ImageIndex: 1, Status: "done", Path: missing}}
		if id == "completed" {
			job.Status, job.EffectiveCount = "completed", 1
		} else {
			rows = append(rows, JobImage{JobID: id, ImageIndex: 2, Status: "running", StartedAt: now})
		}
		if err := db.CreateJob(ctx, job, rows); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.InvalidateDelivery(ctx, "completed", 1, missing); err != ErrTerminal {
		t.Fatal("rewrote completed history")
	}
	if err := db.InvalidateDelivery(ctx, "active", 1, missing+".other"); err != ErrTerminal {
		t.Fatal("stale validation changed another publication")
	}
	if err := db.ReconcileInterruptedJobs(ctx, now, time.Minute, func(id string) bool { return id == "active" }); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"active", "offline", "completed"} {
		job, images, err := db.GetJob(ctx, id)
		if err != nil || len(images) == 0 {
			t.Fatal("missing job")
		}
		if id == "offline" {
			if job.Status != "running" || images[0].Status != "failed" || images[0].Path != "" || images[1].Status != "running" {
				t.Fatal("invalid leased result retained or running sibling changed")
			}
		} else if images[0].Status != "done" || images[0].Path != missing {
			t.Fatal("live delivery or completed history changed")
		}
	}
}
