package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/walker1211/codex-imgen/internal/files"
)

// Some older versions cancelled an image after its successful attempt had
// committed. Check the latest attempt once. If its file is invalid, a later
// unrelated file at the same path must not turn the image into a success.
const latestSuccess = `a.status='done' AND a.attempt=(
    SELECT MAX(attempt) FROM job_image_attempts WHERE job_id=i.job_id AND image_index=i.image_index
)`

const uncheckedOutput = `i.last_error NOT IN ('invalid output','invalid relative output path')`

const pendingWork = `(
    EXISTS (SELECT 1 FROM job_images WHERE job_id=jobs.job_id AND status IN ('queued','running'))
    OR EXISTS (SELECT 1 FROM job_image_attempts WHERE job_id=jobs.job_id AND status='running')
)`

const unfinishedCancellation = `(` + pendingWork + `
    OR EXISTS (SELECT 1 FROM job_images i JOIN job_image_attempts a ON i.job_id=a.job_id AND i.image_index=a.image_index
        WHERE i.job_id=jobs.job_id AND i.status='cancelled' AND ` + uncheckedOutput + ` AND ` + latestSuccess + `)
)`

// ReconcileInterruptedJobs closes abandoned work without invoking a generator.
// An old running/queued row may represent an already billed request. Do not
// assume a queued row is safe to replay, even if it has no attempt record.
func (s *Store) ReconcileInterruptedJobs(ctx context.Context, now time.Time, lease time.Duration, active func(string) bool) error {
	rows, err := s.db.QueryContext(ctx, `SELECT job_id, status FROM jobs
        WHERE (status IN ('queued','running') AND (service_owned=1 OR ?) AND (? OR NOT EXISTS (
          SELECT 1 FROM job_images WHERE job_id=jobs.job_id AND status='running' AND started_at>?
        ))) OR (status='cancelled' AND `+unfinishedCancellation+`)
        OR (status IN ('completed','partial_success','failed') AND `+pendingWork+`)`, s.owner == nil, lease <= 0, now.Add(-lease).Unix())
	if err != nil {
		return err
	}
	defer rows.Close()
	var jobs []Job
	for rows.Next() {
		var job Job
		if err := rows.Scan(&job.JobID, &job.Status); err != nil {
			return err
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Release the single SQLite connection before consulting the service.
	if err := rows.Close(); err != nil {
		return err
	}
	for _, job := range jobs {
		if active != nil && active(job.JobID) {
			continue
		}
		if err := s.closeInterrupted(ctx, job, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) closeInterrupted(ctx context.Context, job Job, now time.Time) error {
	// Older releases committed a successful attempt before the image row.
	// Verify those files outside the write transaction. Never manufacture
	// success from a path in a failed, superseded or incomplete attempt.
	id := job.JobID
	saved, err := s.interruptedOutputs(ctx, id, true)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	switch job.Status {
	case "completed", "partial_success", "failed":
		// An old worker could finish the parent before closing its children.
		// Repair only pending rows. Retention may have removed historical
		// files since delivery, which must not invalidate completed records.
		if err := restoreOutputs(ctx, tx, id, recoveredOutputs{restored: saved.restored}); err != nil {
			return err
		}
		if err := stopPending(ctx, tx, id, "failed", "interrupted", now); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err := restoreOutputs(ctx, tx, id, saved); err != nil {
		return err
	}
	if job.Status == "cancelled" {
		return finishCancelled(ctx, tx, id, now)
	}
	return finishInterrupted(ctx, tx, id, now)
}

type outputCandidate struct {
	index, attempt    int
	status, path, uri string
}

type recoveredOutputs struct {
	invalid, restored []outputCandidate
}

func restoreOutputs(ctx context.Context, tx *sql.Tx, id string, saved recoveredOutputs) error {
	// Verification runs outside this transaction. Only apply it to the
	// original image state and the same, still-current successful attempt.
	const legacyMatch = ` WHERE i.job_id=? AND i.image_index=? AND i.status=? AND ` + uncheckedOutput + `
        AND (i.status!='failed' OR EXISTS (SELECT 1 FROM jobs WHERE job_id=i.job_id AND status IN ('queued','running')))
        AND EXISTS (SELECT 1 FROM job_image_attempts a WHERE a.job_id=i.job_id AND a.image_index=i.image_index
            AND a.attempt=? AND a.path=? AND a.uri=? AND ` + latestSuccess + `)`
	for _, img := range saved.invalid {
		reason, evidence := "invalid output", ""
		if img.path != "" && !filepath.IsAbs(img.path) {
			reason, evidence = "invalid relative output path", img.path
		}
		if img.status != "done" {
			// Keep the original attempt intact for local inspection.
			if _, err := tx.ExecContext(ctx, `UPDATE job_images AS i SET last_error=?,uri=''`+legacyMatch,
				reason, id, img.index, img.status, img.attempt, img.path, img.uri); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE job_images SET status='failed',path=?,uri='',last_error=?
            WHERE job_id=? AND image_index=? AND status='done' AND path=?`, evidence, reason, id, img.index, img.path); err != nil {
			return err
		}
	}
	for _, a := range saved.restored {
		if _, err := tx.ExecContext(ctx, `UPDATE job_images AS i SET status='done',path=?,uri=?,last_error=''`+legacyMatch,
			a.path, a.uri, id, a.index, a.status, a.attempt, a.path, a.uri); err != nil {
			return err
		}
	}
	return nil
}

func finishInterrupted(ctx context.Context, tx *sql.Tx, id string, now time.Time) error {
	result, err := tx.ExecContext(ctx, `UPDATE jobs SET status=(
        SELECT CASE WHEN count(*)=jobs.effective_count AND count(*)>0 THEN 'completed'
            WHEN count(*)>0 THEN 'partial_success' ELSE 'failed' END
        FROM job_images WHERE job_id=jobs.job_id AND status='done'
    ) WHERE job_id=? AND status IN ('running','queued')`, id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if err := stopPending(ctx, tx, id, "failed", "interrupted", now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) interruptedOutputs(ctx context.Context, id string, restart bool) (recoveredOutputs, error) {
	var saved recoveredOutputs
	// Give committed images priority over any legacy attempt referring to
	// the same file. An older successful attempt may have been superseded.
	// An old worker may have marked the image failed after saving the result.
	// Only revisit such failures for abandoned jobs, never live cancellation.
	rows, err := s.db.QueryContext(ctx, `SELECT * FROM (
        SELECT image_index, status, 0 AS attempt, path, uri FROM job_images
        WHERE job_id=? AND status='done'
        UNION ALL
        SELECT i.image_index,i.status,a.attempt,a.path,a.uri FROM job_images i
        JOIN job_image_attempts a ON i.job_id=a.job_id AND i.image_index=a.image_index
        JOIN jobs j ON j.job_id=i.job_id
        WHERE i.job_id=? AND (i.status IN ('queued','running') OR (i.status='cancelled' AND j.status='cancelled')
            OR (? AND i.status='failed' AND j.status IN ('queued','running')))
        AND `+uncheckedOutput+` AND `+latestSuccess+`
        ) ORDER BY status='done' DESC, image_index`, id, id, restart)
	if err != nil {
		return saved, err
	}
	defer rows.Close()
	var candidates []outputCandidate
	for rows.Next() {
		var img outputCandidate
		if err := rows.Scan(&img.index, &img.status, &img.attempt, &img.path, &img.uri); err != nil {
			return saved, err
		}
		candidates = append(candidates, img)
	}
	if err := rows.Err(); err != nil {
		return saved, err
	}
	// Live cancellation normally has no legacy attempts to restore. Avoid
	// re-decoding completed images while other workers await cancellation.
	if !restart && (len(candidates) == 0 || candidates[len(candidates)-1].status == "done") {
		return saved, nil
	}
	var seen []os.FileInfo
	for _, img := range candidates {
		if err := ctx.Err(); err != nil {
			return saved, err
		}
		info := distinctOutput(img.path, seen)
		if info == nil {
			saved.invalid = append(saved.invalid, img)
			continue
		}
		seen = append(seen, info)
		if img.status != "done" {
			saved.restored = append(saved.restored, img)
		}
	}
	return saved, nil
}

func distinctOutput(path string, seen []os.FileInfo) os.FileInfo {
	// The old working directory was never recorded. Resolving a relative
	// path against the restarted service could deliver an unrelated file.
	if !filepath.IsAbs(path) {
		return nil
	}
	info := files.VerifiedImageFile(path)
	if info == nil || slices.ContainsFunc(seen, func(prev os.FileInfo) bool { return os.SameFile(info, prev) }) {
		return nil
	}
	return info
}

func (s *Store) MarkExpiredRunningTasks(ctx context.Context, now time.Time, leaseTimeout time.Duration) error {
	cutoff := now.Add(-leaseTimeout).Unix()
	_, err := s.db.ExecContext(ctx, `UPDATE job_images SET status = 'queued', last_error = 'timeout' WHERE status = 'running' AND started_at IS NOT NULL AND started_at <= ?`, cutoff)
	return err
}

func (s *Store) FinalizeJobsFromImages(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT job_id FROM jobs WHERE status = 'running'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var jobIDs []string
	for rows.Next() {
		var jobID string
		if err := rows.Scan(&jobID); err != nil {
			return err
		}
		jobIDs = append(jobIDs, jobID)
	}
	for _, jobID := range jobIDs {
		var doneCount, failedCount, runningCount, queuedCount int
		if err := s.db.QueryRowContext(ctx, `SELECT
			SUM(CASE WHEN status = 'done' THEN 1 ELSE 0 END),
			SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END),
			SUM(CASE WHEN status = 'running' THEN 1 ELSE 0 END),
			SUM(CASE WHEN status = 'queued' THEN 1 ELSE 0 END)
		FROM job_images WHERE job_id = ?`, jobID).Scan(&doneCount, &failedCount, &runningCount, &queuedCount); err != nil {
			return err
		}
		if runningCount == 0 && queuedCount == 0 {
			status := "failed"
			if doneCount > 0 && failedCount > 0 {
				status = "partial_success"
			} else if doneCount > 0 && failedCount == 0 {
				status = "completed"
			}
			if _, err := s.db.ExecContext(ctx, `UPDATE jobs SET status = ? WHERE job_id = ?`, status, jobID); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}
