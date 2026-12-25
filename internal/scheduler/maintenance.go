package scheduler

import (
	"context"
	"time"

	"github.com/walker1211/codex-imgen/internal/logutil"
	"github.com/walker1211/codex-imgen/internal/notify"
	"github.com/walker1211/codex-imgen/internal/store"
)

type MaintenanceStore interface {
	ReconcileInterruptedJobs(context.Context, time.Time, time.Duration, func(string) bool) error
	ListJobs(context.Context, int) ([]store.Job, error)
	GetJob(context.Context, string) (store.Job, []store.JobImage, error)
	UpdateJobNotification(context.Context, string, string) error
}

type Maintenance struct {
	Store        MaintenanceStore
	Active       func(string) bool
	Now          func() time.Time
	Mailer       notify.Mailer
	LeaseTimeout time.Duration
}

func (m Maintenance) Reconcile(ctx context.Context) error {
	now := time.Now()
	if m.Now != nil {
		now = m.Now()
	}
	leaseTimeout := m.LeaseTimeout
	if leaseTimeout <= 0 {
		leaseTimeout = 30 * time.Minute
	}
	logutil.Printf("maintenance started lease_timeout=%s", leaseTimeout)
	return m.Store.ReconcileInterruptedJobs(ctx, now, leaseTimeout, m.Active)
}

func (m Maintenance) RunOnce(ctx context.Context) error {
	if err := m.Reconcile(ctx); err != nil {
		logutil.Errorf("maintenance failed stage=reconcile error_len=%d", len(err.Error()))
		return err
	}
	jobs, err := m.Store.ListJobs(ctx, 100)
	if err != nil {
		logutil.Errorf("maintenance failed stage=list_jobs error_len=%d", len(err.Error()))
		return err
	}
	for _, job := range jobs {
		logutil.Printf("maintenance notification attempt job_id=%s", job.JobID)
		if err := notify.NotifyFailureIfNeeded(ctx, m.Store, m.Mailer, job.JobID); err != nil {
			logutil.Errorf("maintenance failed stage=notify job_id=%s error_len=%d", job.JobID, len(err.Error()))
			return err
		}
	}
	logutil.Println("maintenance completed")
	return nil
}
