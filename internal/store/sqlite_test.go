package store

import (
	"database/sql"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func hasColumnForTest(t *testing.T, db *sql.DB, table string, column string) bool {
	t.Helper()
	has, err := hasColumn(db, table, column)
	if err != nil {
		t.Fatalf("hasColumn returned error: %v", err)
	}
	return has
}

func TestOpenCreatesSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "imgen.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}
	defer store.Close()

	for _, table := range []string{"jobs", "job_images", "job_events"} {
		if !store.HasTable(table) {
			t.Fatalf("expected table %q to exist", table)
		}
	}
}

func TestOpenCreatesSchemaWithImagesJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "imgen.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}
	defer store.Close()
	if !hasColumnForTest(t, store.db, "jobs", "images_json") {
		t.Fatal("expected jobs.images_json column")
	}
}

func savedTestImage(t *testing.T) string {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "saved.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return f.Name()
}

func TestCancellationLosesAfterLastImageCommits(t *testing.T) {
	db := openAttemptTestStore(t)
	ctx := t.Context()
	for _, status := range []string{"running", "completed", "partial_success", "failed"} {
		job := Job{JobID: status, Status: status, EffectiveCount: 1}
		image := JobImage{JobID: status, ImageIndex: 1, Status: "done", Path: savedTestImage(t)}
		if status == "failed" {
			image.Status = "failed"
			image.Path = ""
		}
		if err := db.CreateJob(ctx, job, []JobImage{image}); err != nil {
			t.Fatal(err)
		}
		if err := db.CancelJob(ctx, status); err != ErrTerminal {
			t.Fatalf("cancel accepted for %s", status)
		}
		got, images, err := db.GetJob(ctx, status)
		if err != nil || got.Status != status || images[0].Status != image.Status || images[0].Path != image.Path {
			t.Fatal("terminal state changed")
		}
	}
}

func TestOnlyOneServiceCanOwnDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.db")
	db, err := OpenService(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if db.owner != nil {
			_ = db.Close()
		}
	})
	if err := db.CreateJob(t.Context(), Job{JobID: "live", Status: "queued"}, nil); err != nil {
		t.Fatal(err)
	}
	paths := []string{path, path + "?", "file:" + path}
	if os.Symlink(path, path+".alias") == nil {
		paths = append(paths, path+".alias")
	}
	for _, other := range paths {
		if second, err := OpenService(other); err == nil {
			second.Close()
			t.Fatal("second owner acquired live database")
		}
	}
	if job, _, err := db.GetJob(t.Context(), "live"); err != nil || job.Status != "queued" {
		t.Fatal("live job affected")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := OpenService(path)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
}

func TestRestoreVerifiedLegacyAttemptAfterCrash(t *testing.T) {
	db := openAttemptTestStore(t)
	ctx := t.Context()
	img := savedTestImage(t)
	broken := filepath.Join(t.TempDir(), "broken.png")
	if err := os.WriteFile(broken, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	committed := savedTestImage(t)
	images := []JobImage{
		{JobID: "legacy", ImageIndex: 1, Status: "running"},
		{JobID: "legacy", ImageIndex: 2, Status: "queued"},
		{JobID: "legacy", ImageIndex: 3, Status: "queued"},
		{JobID: "legacy", ImageIndex: 4, Status: "running"},
		{JobID: "legacy", ImageIndex: 5, Status: "done", Path: committed},
	}
	if err := db.CreateJob(ctx, Job{JobID: "legacy", EffectiveCount: len(images), Status: "running"}, images); err != nil {
		t.Fatal(err)
	}
	for i, path := range []string{img, broken, committed, savedTestImage(t)} {
		if _, err := db.db.Exec(`INSERT INTO job_image_attempts(job_id,image_index,attempt,status,path) VALUES('legacy',?,1,'done',?)`, i+1, path); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.db.Exec(`INSERT INTO job_image_attempts(job_id,image_index,attempt,status) VALUES('legacy',4,2,'failed')`); err != nil {
		t.Fatal(err)
	}
	if err := db.ReconcileInterruptedJobs(ctx, time.Now(), 0, nil); err != nil {
		t.Fatal(err)
	}
	job, got, err := db.GetJob(ctx, "legacy")
	if err != nil || job.Status != "partial_success" || len(got) != len(images) || got[0].Status != "done" ||
		got[0].Path != img || got[4].Status != "done" || got[4].Path != committed {
		t.Fatal("lost valid image")
	}
	for _, row := range got[1:4] {
		if row.Status != "failed" || row.Path != "" {
			t.Fatal("accepted broken, duplicate or superseded attempt")
		}
	}
}

func TestServiceCannotBypassOwnershipWithDanglingAlias(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.db")
	if err := os.Symlink(path, path+".alias"); err != nil {
		t.Skip("symlinks unavailable")
	}
	alias, err := OpenService(path + ".alias")
	if err != nil {
		return
	}
	defer alias.Close()
	if second, err := OpenService(path); err == nil {
		second.Close()
		t.Fatal("same database acquired twice")
	}
}

func TestCancelDuringLegacyLeaseRestoresVerifiedOutputs(t *testing.T) {
	ctx := t.Context()
	file := savedTestImage(t)
	for _, tc := range []struct {
		name      string
		count     int
		path      string
		status    string
		cancelErr error
	}{
		{"complete", 1, file, "completed", ErrTerminal},
		{"partial", 2, file, "cancelled", nil},
		{"missing", 1, file + ".missing", "cancelled", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openAttemptTestStore(t)
			now := time.Now()
			rows := []JobImage{{JobID: "legacy", ImageIndex: 1, Status: "running", StartedAt: now}}
			if tc.count == 2 {
				rows = append(rows, JobImage{JobID: "legacy", ImageIndex: 2, Status: "queued"})
			}
			if err := db.CreateJob(ctx, Job{JobID: "legacy", Status: "running", EffectiveCount: tc.count}, rows); err != nil {
				t.Fatal(err)
			}
			if _, err := db.db.Exec(`INSERT INTO job_image_attempts(job_id,image_index,attempt,status,path) VALUES('legacy',1,1,'done',?)`, tc.path); err != nil {
				t.Fatal(err)
			}
			if err := db.ReconcileInterruptedJobs(ctx, now, time.Minute, nil); err != nil {
				t.Fatal(err)
			}
			if job, _, err := db.GetJob(ctx, "legacy"); err != nil || job.Status != "running" {
				t.Fatal("lease ignored")
			}
			if err := db.CancelJob(ctx, "legacy"); err != tc.cancelErr {
				t.Fatalf("unexpected cancellation result: %v", err)
			}
			if err := db.ReconcileInterruptedJobs(ctx, now.Add(time.Hour), time.Minute, nil); err != nil {
				t.Fatal(err)
			}
			j, imgs, err := db.GetJob(ctx, "legacy")
			if err != nil || j.Status != tc.status || len(imgs) != tc.count {
				t.Fatal("incorrect parent status")
			}
			if tc.path == file {
				if imgs[0].Status != "done" || imgs[0].Path != tc.path {
					t.Fatal("verified output was lost")
				}
			} else if imgs[0].Status != "cancelled" || imgs[0].Path != "" {
				t.Fatal("missing file restored")
			}
			if tc.count == 2 && imgs[1].Status != "cancelled" {
				t.Fatal("pending image not cancelled")
			}
		})
	}
}

func TestReconcileDanglingAttemptUnderTerminalJob(t *testing.T) {
	db := openAttemptTestStore(t)
	ctx := t.Context()
	for _, status := range []string{"failed", "partial_success", "cancelled"} {
		if err := db.CreateJob(ctx, Job{JobID: status, Status: status, EffectiveCount: 1}, []JobImage{{JobID: status, ImageIndex: 1, Status: "failed"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := db.db.Exec(`INSERT INTO job_image_attempts(job_id,image_index,attempt,status,started_at) VALUES(?,1,1,'running',10)`, status); err != nil {
			t.Fatal(err)
		}
		for _, ts := range []int64{20, 30} {
			if err := db.ReconcileInterruptedJobs(ctx, time.Unix(ts, 0), time.Minute, nil); err != nil {
				t.Fatal(err)
			}
		}
		j, _, err := db.GetJob(ctx, status)
		if err != nil || j.Status != status {
			t.Fatal("terminal parent changed")
		}
		at, err := db.ListImageAttempts(ctx, status)
		want := "failed"
		if status == "cancelled" {
			want = "cancelled"
		}
		if err != nil || len(at) != 1 || at[0].Status != want || at[0].FinishedAt.Unix() != 20 || at[0].DurationMS != 10000 {
			t.Fatal("dangling attempt not finalized exactly once")
		}
	}
}

func TestLegacyCancelledJobClosesPendingChildren(t *testing.T) {
	for _, mode := range []string{"maintenance", "repeat cancel"} {
		t.Run(mode, func(t *testing.T) {
			db := openAttemptTestStore(t)
			ctx := t.Context()
			now := time.Unix(100, 0)
			done, saved := savedTestImage(t), savedTestImage(t)
			rows := []JobImage{
				{JobID: "old", ImageIndex: 1, Status: "done", Path: done},
				{JobID: "old", ImageIndex: 2, Status: "running", StartedAt: now},
				{JobID: "old", ImageIndex: 3, Status: "running", StartedAt: now},
				{JobID: "old", ImageIndex: 4, Status: "queued"},
			}
			if err := db.CreateJob(ctx, Job{JobID: "old", Status: "cancelled", EffectiveCount: len(rows)}, rows); err != nil {
				t.Fatal(err)
			}
			if _, err := db.db.Exec(`INSERT INTO job_image_attempts(job_id,image_index,attempt,status,path,started_at)
                VALUES ('old',2,1,'done',?,100), ('old',3,1,'running','',100)`, saved); err != nil {
				t.Fatal(err)
			}
			var finished time.Time
			for i := range 2 {
				if mode == "maintenance" {
					if err := db.ReconcileInterruptedJobs(ctx, now.Add(time.Duration(i+1)*time.Hour), time.Minute, nil); err != nil {
						t.Fatal(err)
					}
				} else if err := db.CancelJob(ctx, "old"); err != ErrAlreadyCancelled {
					t.Fatalf("repeat cancel returned %v", err)
				}
				job, images, err := db.GetJob(ctx, "old")
				if err != nil || job.Status != "cancelled" || len(images) != len(rows) ||
					images[0].Status != "done" || images[0].Path != done || images[1].Status != "done" || images[1].Path != saved ||
					images[2].Status != "cancelled" || images[3].Status != "cancelled" {
					t.Fatal("lost saved images or left pending children after cancellation")
				}
				at, err := db.ListImageAttempts(ctx, "old")
				if err != nil || len(at) != 2 || at[0].Status != "done" || at[1].Status != "cancelled" || at[1].FinishedAt.IsZero() ||
					(i > 0 && !at[1].FinishedAt.Equal(finished)) {
					t.Fatal("cancelled attempt not closed exactly once")
				}
				finished = at[1].FinishedAt
			}
		})
	}
}

func TestInterruptedJobRequiresDistinctDecodableOutputs(t *testing.T) {
	dir := t.TempDir()
	valid, other := savedTestImage(t), savedTestImage(t)
	missing, empty, broken := filepath.Join(dir, "missing"), filepath.Join(dir, "empty"), filepath.Join(dir, "broken")
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(broken, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	type testCase struct {
		name, status string
		paths        []string
		kept         int
	}
	cases := []testCase{
		{"good", "completed", []string{valid, other}, 2},
		{"missing", "failed", []string{missing}, 0},
		{"invalid", "failed", []string{"", empty, broken, dir}, 0},
		{"mixed", "partial_success", []string{valid, broken, missing}, 1},
		{"reused", "partial_success", []string{valid, valid}, 1},
	}
	alias := filepath.Join(dir, "alias")
	if os.Link(valid, alias) == nil {
		cases = append(cases, testCase{"hard link", "partial_success", []string{valid, alias}, 1})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := openAttemptTestStore(t)
			ctx := t.Context()
			var rows []JobImage
			for i, path := range tc.paths {
				rows = append(rows, JobImage{JobID: "old", ImageIndex: i + 1, Status: "done", Path: path, URI: "stale"})
			}
			if err := db.CreateJob(ctx, Job{JobID: "old", Status: "running", EffectiveCount: len(rows)}, rows); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := db.ReconcileInterruptedJobs(ctx, time.Now(), time.Minute, nil); err != nil {
					t.Fatal(err)
				}
				job, images, err := db.GetJob(ctx, "old")
				if err != nil || job.Status != tc.status || len(images) != len(rows) {
					t.Fatalf("unexpected recovery status %q, want %q", job.Status, tc.status)
				}
				for i, img := range images {
					if i < tc.kept {
						if img.Status != "done" || img.Path != tc.paths[i] {
							t.Fatal("valid image lost")
						}
					} else if img.Status != "failed" || img.Path != "" || img.URI != "" {
						t.Fatal("invalid image still reported as a delivery")
					}
				}
			}
		})
	}
}

func TestCloseOrdersProcessLaunchBeforeOwnerRelease(t *testing.T) {
	db, err := OpenService(filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- db.LaunchProcess(func() error {
			close(entered)
			<-release
			return db.Lifetime().Err()
		})
	}()
	<-entered
	closed := make(chan error, 1)
	go func() { closed <- db.Close() }()
	select {
	case <-db.Lifetime().Done():
		close(release)
		t.Fatal("closed during process admission")
	case <-time.After(30 * time.Millisecond):
		close(release)
	}
	if <-done != nil || <-closed != nil {
		t.Fatal("process admission and shutdown were not ordered")
	}
	if err := db.LaunchProcess(func() error { t.Fatal("launched after shutdown"); return nil }); err == nil {
		t.Fatal("accepted process after shutdown")
	}
}
