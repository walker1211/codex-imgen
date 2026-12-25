package store

import (
	"context"
	"database/sql"
	"time"
)

func (s *Store) CreateJob(ctx context.Context, job Job, images []JobImage) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO jobs (job_id, prompt, images_json, requested_count, effective_count, requested_concurrency, effective_concurrency, status, notification_status, service_owned) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, job.JobID, job.Prompt, job.ImagesJSON, job.RequestedCount, job.EffectiveCount, job.RequestedConcurrency, job.EffectiveConcurrency, job.Status, job.NotificationStatus, s.owner != nil); err != nil {
		return err
	}
	for _, image := range images {
		if _, err := tx.ExecContext(ctx, `INSERT INTO job_images (job_id, image_index, status, path, uri, last_error, started_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, image.JobID, image.ImageIndex, image.Status, image.Path, image.URI, image.LastError, image.StartedAt.Unix()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) GetJob(ctx context.Context, jobID string) (Job, []JobImage, error) {
	var job Job
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Job{}, nil, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `SELECT job_id, prompt, images_json, requested_count, effective_count, requested_concurrency, effective_concurrency, status, notification_status FROM jobs WHERE job_id = ?`, jobID).Scan(&job.JobID, &job.Prompt, &job.ImagesJSON, &job.RequestedCount, &job.EffectiveCount, &job.RequestedConcurrency, &job.EffectiveConcurrency, &job.Status, &job.NotificationStatus)
	if err != nil {
		if err == sql.ErrNoRows {
			return Job{}, nil, ErrNotFound
		}
		return Job{}, nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT job_id, image_index, status, path, uri, last_error, started_at,
	    COALESCE((SELECT detail FROM job_image_attempt_phases p
	              WHERE p.job_id=i.job_id AND p.image_index=i.image_index AND p.phase=?
	              ORDER BY p.attempt DESC LIMIT 1), '')
	    FROM job_images i WHERE job_id = ? ORDER BY image_index`, UsagePhase, jobID)
	if err != nil {
		return Job{}, nil, err
	}
	defer rows.Close()
	var images []JobImage
	for rows.Next() {
		var image JobImage
		var startedAt int64
		if err := rows.Scan(&image.JobID, &image.ImageIndex, &image.Status, &image.Path, &image.URI, &image.LastError, &startedAt, &image.UsageJSON); err != nil {
			return Job{}, nil, err
		}
		if startedAt > 0 {
			image.StartedAt = unixTime(startedAt)
		}
		images = append(images, image)
	}
	return job, images, rows.Err()
}

func (s *Store) ListJobs(ctx context.Context, limit int) ([]Job, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT job_id, prompt, images_json, requested_count, effective_count, requested_concurrency, effective_concurrency, status, notification_status FROM jobs ORDER BY rowid DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []Job
	for rows.Next() {
		var job Job
		if err := rows.Scan(&job.JobID, &job.Prompt, &job.ImagesJSON, &job.RequestedCount, &job.EffectiveCount, &job.RequestedConcurrency, &job.EffectiveConcurrency, &job.Status, &job.NotificationStatus); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (s *Store) CancelJob(ctx context.Context, jobID string) error {
	return s.cancelJob(ctx, jobID, false)
}

// CancelInterruptedJob also verifies completed files when no live worker
// owns the job, even if its pre-restart lease has not expired yet.
func (s *Store) CancelInterruptedJob(ctx context.Context, jobID string) error {
	return s.cancelJob(ctx, jobID, true)
}

func (s *Store) cancelJob(ctx context.Context, jobID string, interrupted bool) error {
	if s.owner != nil || interrupted {
		var status string
		var owned, unfinished bool
		err := s.db.QueryRowContext(ctx, `SELECT status, service_owned,
            CASE WHEN status='cancelled' THEN `+unfinishedCancellation+` ELSE 0 END
            FROM jobs WHERE job_id=?`, jobID).Scan(&status, &owned, &unfinished)
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		switch status {
		case "queued", "running":
			if s.owner != nil && !owned {
				return ErrLegacyJobs
			}
		case "cancelled":
			if !unfinished {
				return ErrAlreadyCancelled
			}
		default:
			return ErrTerminal
		}
	}
	// A legacy job may still be within its lease with the successful attempt
	// committed but the image row pending. Preserve it before cancelling.
	saved, err := s.interruptedOutputs(ctx, jobID, interrupted)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := restoreOutputs(ctx, tx, jobID, saved); err != nil {
		return err
	}
	// The last image may have committed before the worker aggregates the job.
	// In that window cancellation must also lose to completion.
	result, err := tx.ExecContext(ctx, `UPDATE jobs SET status='cancelled'
        WHERE job_id=? AND status IN ('queued','running')
        AND EXISTS (SELECT 1 FROM job_images WHERE job_id=jobs.job_id AND status IN ('queued','running'))`, jobID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		var status string
		err := tx.QueryRowContext(ctx, `SELECT status FROM jobs WHERE job_id=?`, jobID).Scan(&status)
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status == "cancelled" {
			// An older service could crash between cancelling the parent
			// and closing its children. A repeated cancel completes that work.
			if err := finishCancelled(ctx, tx, jobID, time.Now()); err != nil {
				return err
			}
			return ErrAlreadyCancelled
		}
		if (interrupted || len(saved.restored) > 0) && (status == "running" || status == "queued") {
			// No work remains after restoration. Commit the recovered result.
			if err := finishInterrupted(ctx, tx, jobID, time.Now()); err != nil {
				return err
			}
		}
		return ErrTerminal
	}
	return finishCancelled(ctx, tx, jobID, time.Now())
}

func finishCancelled(ctx context.Context, tx *sql.Tx, jobID string, now time.Time) error {
	if err := stopPending(ctx, tx, jobID, "cancelled", "cancelled", now); err != nil {
		return err
	}
	return tx.Commit()
}

func stopPending(ctx context.Context, tx *sql.Tx, jobID, status, reason string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE job_images SET status=?,
        last_error=CASE WHEN last_error IN ('invalid output','invalid relative output path') THEN last_error ELSE ? END
        WHERE job_id=? AND status IN ('queued','running')`, status, reason, jobID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE job_image_attempts SET status=?, last_error=?, finished_at=?, duration_ms=MAX(0,?-started_at)*1000
        WHERE job_id=? AND status='running'`, status, reason, now.Unix(), now.Unix(), jobID)
	return err
}

func requireTransition(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrTerminal
	}
	return err
}

func (s *Store) UpdateJobStatus(ctx context.Context, jobID string, status string) error {
	const update = `UPDATE jobs SET status = ? WHERE job_id = ? AND status IN ('queued','running')`
	if status == "running" || status == "queued" {
		return requireTransition(s.db.ExecContext(ctx, update, status, jobID))
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if status == "cancelled" {
		// Workers may have stopped locally before the cancellation could
		// commit. A fully completed job must still win the race.
		if err := requireTransition(tx.ExecContext(ctx, update+`
            AND EXISTS (SELECT 1 FROM job_images WHERE job_id=jobs.job_id
              AND status IN ('queued','running','cancelled'))`, status, jobID)); err != nil {
			return err
		}
		return finishCancelled(ctx, tx, jobID, time.Now())
	}
	if err := requireTransition(tx.ExecContext(ctx, update, status, jobID)); err != nil {
		return err
	}
	// All workers have returned. A failed attempt write must not leave a
	// running child behind a terminal parent.
	if err := stopPending(ctx, tx, jobID, "failed", "interrupted", time.Now()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) StartImageRun(ctx context.Context, jobID string, imageIndex int, now time.Time) error {
	return requireTransition(s.db.ExecContext(ctx, `UPDATE job_images SET status = 'running', started_at = ? WHERE job_id = ? AND image_index = ? AND status='queued'`, now.Unix(), jobID, imageIndex))
}

func (s *Store) UpdateImageStatus(ctx context.Context, jobID string, imageIndex int, status string) error {
	return requireTransition(s.db.ExecContext(ctx, `UPDATE job_images SET status = ? WHERE job_id = ? AND image_index = ? AND status IN ('queued','running')`, status, jobID, imageIndex))
}

func (s *Store) UpdateImageResult(ctx context.Context, jobID string, imageIndex int, status string, path string, uri string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE job_images SET status = ?, path = ?, uri = ? WHERE job_id = ? AND image_index = ?`, status, path, uri, jobID, imageIndex)
	return err
}

func (s *Store) CancelOutstandingImages(ctx context.Context, jobID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE job_images SET status = 'cancelled' WHERE job_id = ? AND status != 'done'`, jobID)
	return err
}

func (s *Store) UpdateJobNotification(ctx context.Context, jobID string, status string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET notification_status = ? WHERE job_id = ?`, status, jobID)
	return err
}
