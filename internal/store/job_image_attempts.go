package store

import (
	"context"
	"database/sql"
	"time"
)

func (s *Store) StartImageAttempt(ctx context.Context, jobID string, imageIndex int, attempt int, startedAt time.Time) error {
	result, err := s.db.ExecContext(ctx, `INSERT INTO job_image_attempts (job_id, image_index, attempt, status, started_at) SELECT ?, ?, ?, 'running', ?
        WHERE NOT EXISTS (SELECT 1 FROM job_images WHERE job_id=? AND image_index=? AND status!='running')
		ON CONFLICT(job_id, image_index, attempt) DO UPDATE SET
			status = 'running',
			started_at = excluded.started_at,
			finished_at = 0,
			duration_ms = 0,
			path = '',
			uri = '',
			last_error = '',
			stdout_tail = '',
			stderr_tail = ''`, jobID, imageIndex, attempt, startedAt.Unix(), jobID, imageIndex)
	return requireTransition(result, err)
}

// UsageReceipt contains only the validated, serialized image counters.
// It is committed in the same transaction as the delivered output.
type UsageReceipt struct {
	Detail    string
	ElapsedMS int64
}

func (s *Store) FinishImageAttempt(ctx context.Context, jobID string, imageIndex int, attempt int, status string, finishedAt time.Time, path string, uri string, lastError string, stdoutTail string, stderrTail string, usage *UsageReceipt) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var startedAt int64
	if err := tx.QueryRowContext(ctx, `SELECT started_at FROM job_image_attempts WHERE job_id = ? AND image_index = ? AND attempt = ?`, jobID, imageIndex, attempt).Scan(&startedAt); err != nil {
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		return err
	}
	durationMS := finishedAt.Sub(unixTime(startedAt)).Milliseconds()
	if durationMS < 0 {
		durationMS = 0
	}
	result, err := tx.ExecContext(ctx, `UPDATE job_image_attempts SET status = ?, finished_at = ?, duration_ms = ?, path = ?, uri = ?, last_error = ?, stdout_tail = ?, stderr_tail = ? WHERE job_id = ? AND image_index = ? AND attempt = ? AND status='running'`, status, finishedAt.Unix(), durationMS, path, uri, lastError, stdoutTail, stderrTail, jobID, imageIndex, attempt)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected != 1 {
		return ErrNotFound
	}
	// Commit the successful attempt and its visible output together. A
	// concurrent cancellation either preserves both or wins before either.
	if status == "done" {
		image, err := tx.ExecContext(ctx, `UPDATE job_images SET status='done',path=?,uri=?
            WHERE job_id=? AND image_index=? AND status='running'`, path, uri, jobID, imageIndex)
		if err != nil {
			return err
		}
		if usage != nil {
			// Standalone legacy attempts have no image row. A receipt, however,
			// must belong to the image committed by this transaction.
			if err := requireTransition(image, nil); err != nil {
				return err
			}
			if err := requireTransition(tx.ExecContext(ctx, upsertAttemptPhase, jobID, imageIndex, attempt, UsagePhase, finishedAt.UnixMilli(), usage.ElapsedMS, usage.Detail)); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *Store) ListImageAttempts(ctx context.Context, jobID string) ([]JobImageAttempt, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT job_id, image_index, attempt, status, started_at, finished_at, duration_ms, path, uri, last_error, stdout_tail, stderr_tail FROM job_image_attempts WHERE job_id = ? ORDER BY image_index, attempt`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var attempts []JobImageAttempt
	for rows.Next() {
		var attempt JobImageAttempt
		var startedAt int64
		var finishedAt int64
		if err := rows.Scan(&attempt.JobID, &attempt.ImageIndex, &attempt.Attempt, &attempt.Status, &startedAt, &finishedAt, &attempt.DurationMS, &attempt.Path, &attempt.URI, &attempt.LastError, &attempt.StdoutTail, &attempt.StderrTail); err != nil {
			return nil, err
		}
		if startedAt > 0 {
			attempt.StartedAt = unixTime(startedAt)
		}
		if finishedAt > 0 {
			attempt.FinishedAt = unixTime(finishedAt)
		}
		attempts = append(attempts, attempt)
	}
	return attempts, rows.Err()
}
