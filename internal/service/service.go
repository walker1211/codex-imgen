package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	api "github.com/walker1211/codex-imgen/internal/api"
	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/codex"
	"github.com/walker1211/codex-imgen/internal/files"
	"github.com/walker1211/codex-imgen/internal/logutil"
	"github.com/walker1211/codex-imgen/internal/notify"
	"github.com/walker1211/codex-imgen/internal/result"
	"github.com/walker1211/codex-imgen/internal/store"
)

type JobStore interface {
	Lifetime() context.Context
	LaunchProcess(func() error) error
	CancelInterruptedJob(context.Context, string) error
	CreateJob(context.Context, store.Job, []store.JobImage) error
	GetJob(context.Context, string) (store.Job, []store.JobImage, error)
	ListJobs(context.Context, int) ([]store.Job, error)
	CancelJob(context.Context, string) error
	UpdateJobStatus(context.Context, string, string) error
	StartImageRun(context.Context, string, int, time.Time) error
	UpdateImageStatus(context.Context, string, int, string) error
	InvalidateDelivery(context.Context, string, int, string) error
	StartImageAttempt(context.Context, string, int, int, time.Time) error
	FinishImageAttempt(context.Context, string, int, int, string, time.Time, string, string, string, string, string, *store.UsageReceipt) error
	RecordImageAttemptPhase(context.Context, string, int, int, string, time.Time, int64, string) error
}

type Service struct {
	Store                 JobStore
	Generator             backend.Generator
	PromptPrefix          string
	PromptPrelude         string
	DefaultJobConcurrency int
	MaxJobConcurrency     int
	MaxCountPerJob        int
	ImageInputDir         string
	Now                   func() time.Time
	RetryDelays           []time.Duration
	MaxAttempts           int
	Publisher             interface{ Publish(notify.Event) }
	mu                    sync.Mutex
	active                map[string]*activeJob
}

// Cancellation and admission from the shared queue are ordered per job.
// Never hold this lock during generation or while waiting for a queue slot.
type activeJob struct {
	mu          sync.Mutex
	cancel      context.CancelFunc
	launch      func(func() error) error
	cancelEvent sync.Once
	confirmed   []atomic.Bool
}

func (j *activeJob) imageConfirmed(index int) bool {
	return index > 0 && index <= len(j.confirmed) && j.confirmed[index-1].Load()
}

func (j *activeJob) checkStart(ctx context.Context) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return ctx.Err()
}

// Commit cancellation and launch the actual child under the same gate.
// Do not hold it during phase recording, command lookup or process execution.
func (j *activeJob) startProcess(ctx context.Context, start func() error) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return j.launch(start)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) retryDelays() []time.Duration {
	if len(s.RetryDelays) > 0 {
		return s.RetryDelays
	}
	return []time.Duration{5 * time.Second, 15 * time.Second}
}

func (s *Service) retryDelay(attempt int) time.Duration {
	delays := s.retryDelays()
	if attempt <= 0 {
		return delays[0]
	}
	index := attempt - 1
	if index >= len(delays) {
		index = len(delays) - 1
	}
	return delays[index]
}

func (s *Service) maxAttempts() int {
	if s.MaxAttempts > 0 {
		return s.MaxAttempts
	}
	return 3
}

func (s *Service) publish(event notify.Event) {
	if s.Publisher != nil {
		s.Publisher.Publish(event)
	}
}

func normalizeImagePaths(paths []string, inputDir string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	if strings.TrimSpace(inputDir) == "" {
		inputDir = "."
	}
	root, err := files.ResolveDirectory(inputDir)
	if err != nil {
		return nil, errors.New("image path must be accessible")
	}

	var result []string
	for _, imagePath := range paths {
		trimmed := strings.TrimSpace(imagePath)
		if trimmed == "" {
			return nil, errors.New("image path must not be blank")
		}
		if !filepath.IsLocal(trimmed) {
			return nil, errors.New("image path must stay within image input directory")
		}
		result = append(result, filepath.Join(root, filepath.Clean(trimmed)))
	}
	return result, nil
}

func validateImageFiles(paths []string) error {
	for _, abs := range paths {
		info, err := os.Stat(abs)
		if err != nil {
			if os.IsNotExist(err) {
				return errors.New("image path not found")
			}
			return errors.New("image path must be accessible")
		}
		if !info.Mode().IsRegular() {
			return errors.New("image path must be a regular file")
		}
	}
	return nil
}

func decodeJobImages(job store.Job) ([]string, error) {
	if strings.TrimSpace(job.ImagesJSON) == "" {
		return nil, nil
	}
	var images []string
	if err := json.Unmarshal([]byte(job.ImagesJSON), &images); err != nil {
		return nil, err
	}
	return images, nil
}

func tailString(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(value) <= limit {
		return value
	}
	start := len(value) - limit
	for start < len(value) && !utf8.RuneStart(value[start]) {
		start++
	}
	return value[start:]
}

func (s *Service) CreateJob(req api.CreateJobRequest) (api.CreateJobResult, error) {
	if req.Concurrency < 0 {
		return api.CreateJobResult{}, errors.New("invalid concurrency")
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return api.CreateJobResult{}, errors.New("prompt is required")
	}
	normalizedImages, err := normalizeImagePaths(req.Images, s.ImageInputDir)
	if err != nil {
		return api.CreateJobResult{}, err
	}
	// Pin inputs before the final existence check, including time spent in
	// the shared queue when the input and delivery directories overlap.
	ctx, finishBatch := backend.WithDeliveryBatch(s.Store.Lifetime())
	handedOff := false
	defer func() {
		if !handedOff {
			finishBatch()
		}
	}()
	if err := backend.ProtectBatchInputs(ctx, s.Generator, normalizedImages); err != nil {
		if errors.Is(err, backend.ErrReferenceCapacity) {
			return api.CreateJobResult{}, api.ErrReferenceCapacity
		}
		return api.CreateJobResult{}, errors.New("image path must be accessible for reading")
	}
	if err := validateImageFiles(normalizedImages); err != nil {
		return api.CreateJobResult{}, err
	}
	imagesJSON, err := json.Marshal(normalizedImages)
	if err != nil {
		return api.CreateJobResult{}, err
	}
	jobID := fmt.Sprintf("job_%d", s.now().UnixNano())
	count := req.Count
	if count <= 0 {
		count = 1
	}
	maxCount := s.MaxCountPerJob
	if maxCount <= 0 {
		maxCount = 10
	}
	if count > maxCount {
		count = maxCount
	}
	concurrency := req.Concurrency
	if concurrency <= 0 {
		concurrency = s.DefaultJobConcurrency
		if concurrency <= 0 {
			concurrency = 2
		}
	}
	maxJobConcurrency := s.MaxJobConcurrency
	if maxJobConcurrency <= 0 {
		maxJobConcurrency = 10
	}
	if concurrency > maxJobConcurrency {
		concurrency = maxJobConcurrency
	}
	if concurrency > count {
		concurrency = count
	}
	job := store.Job{
		JobID:                jobID,
		Prompt:               req.Prompt,
		ImagesJSON:           string(imagesJSON),
		RequestedCount:       req.Count,
		EffectiveCount:       count,
		RequestedConcurrency: req.Concurrency,
		EffectiveConcurrency: concurrency,
		Status:               "queued",
		NotificationStatus:   "pending",
	}
	var images []store.JobImage
	for i := 1; i <= count; i++ {
		images = append(images, store.JobImage{JobID: jobID, ImageIndex: i, Status: "queued"})
	}
	// Register ownership before maintenance can observe an unclaimed job.
	s.mu.Lock()
	if err := s.Store.CreateJob(context.Background(), job, images); err != nil {
		s.mu.Unlock()
		return api.CreateJobResult{}, err
	}
	var active *activeJob
	if s.Generator != nil {
		active = &activeJob{launch: s.Store.LaunchProcess, confirmed: make([]atomic.Bool, count)}
		ctx, active.cancel = context.WithCancel(ctx)
		if s.active == nil {
			s.active = make(map[string]*activeJob)
		}
		s.active[jobID] = active
	}
	s.mu.Unlock()
	logutil.Printf("job created job_id=%s count=%d concurrency=%d images=%d", jobID, count, concurrency, len(normalizedImages))
	s.publish(notify.Event{Type: "job.created", JobID: jobID, Status: "queued"})
	if active != nil {
		handedOff = true
		go func() {
			defer active.cancel()
			defer func() { s.mu.Lock(); delete(s.active, jobID); s.mu.Unlock() }()
			defer finishBatch()
			if err := s.runJob(ctx, job, active); err != nil && ctx.Err() == nil {
				logutil.Errorf("job execution failed job_id=%s error_len=%d", jobID, len(err.Error()))
			}
		}()
	}
	return api.CreateJobResult{JobID: jobID, Status: "queued"}, nil
}

func (s *Service) Active(jobID string) bool {
	return s.activeJob(jobID) != nil
}

func (s *Service) activeJob(jobID string) *activeJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active[jobID]
}

func (s *Service) finishImageError(ctx context.Context, jobID string, index int) {
	if ctx.Err() != nil {
		s.cancelImage(jobID, index)
		return
	}
	if err := s.Store.UpdateImageStatus(context.Background(), jobID, index, "failed"); err != nil {
		return
	}
	s.publishImageFailure(jobID, index)
}

func (s *Service) publishImageFailure(jobID string, index int) {
	logutil.Warnf("image failed job_id=%s image_index=%d", jobID, index)
	s.publish(notify.Event{Type: "image.failed", JobID: jobID, Index: index, Status: "failed"})
}

func (s *Service) cancelImage(jobID string, index int) {
	// A lost acknowledgement can hide an already committed successful
	// image. Never publish cancellation for such a result.
	if err := s.Store.UpdateImageStatus(s.Store.Lifetime(), jobID, index, "cancelled"); err != nil {
		if !errors.Is(err, store.ErrTerminal) {
			return
		}
		_, images, readErr := s.Store.GetJob(s.Store.Lifetime(), jobID)
		if readErr != nil || !slices.ContainsFunc(images, func(image store.JobImage) bool {
			return image.ImageIndex == index && image.Status == "cancelled"
		}) {
			return
		}
	}
	logutil.Printf("image cancelled job_id=%s image_index=%d", jobID, index)
	s.publish(notify.Event{Type: "image.cancelled", JobID: jobID, Index: index, Status: "cancelled"})
}

func (s *Service) runJob(ctx context.Context, job store.Job, active *activeJob) error {
	// The job context stops generation. Only closing the store can stop
	// reconciliation of an unacknowledged cancellation, even before startup.
	err := s.runWorkers(ctx, job, active)
	// A cancellation may commit before the initial "running" write, even
	// if the caller has not yet received its acknowledgement.
	if err != nil && !errors.Is(err, store.ErrTerminal) && ctx.Err() == nil {
		return err
	}
	return s.retryStorage(s.Store.Lifetime(), func() error {
		return s.finishJob(job, active, ctx.Err() != nil)
	})
}

func (s *Service) runWorkers(ctx context.Context, job store.Job, active *activeJob) error {
	if err := s.retryStorage(ctx, func() error { return s.Store.UpdateJobStatus(ctx, job.JobID, "running") }); err != nil {
		return err
	}
	logutil.Printf("job started job_id=%s count=%d concurrency=%d", job.JobID, job.EffectiveCount, job.EffectiveConcurrency)
	s.publish(notify.Event{Type: "job.started", JobID: job.JobID, Status: "running"})
	prompt := codex.BuildPrompt(s.PromptPrelude, s.PromptPrefix, job.Prompt)
	jobImages, jobImagesErr := decodeJobImages(job)
	// Bound each job before entering the shared submit/realtime queue.
	var wg sync.WaitGroup
	work := make(chan int)
	for range job.EffectiveConcurrency {
		wg.Go(func() {
			for index := range work {
				if ctx.Err() != nil {
					return
				}
				s.runJobImage(ctx, job, active, index, prompt, jobImages, jobImagesErr)
			}
		})
	}
dispatch:
	for index := 1; index <= job.EffectiveCount; index++ {
		select {
		case work <- index:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(work)
	wg.Wait()
	return nil
}

// Only repeat idempotent database work. Generation and publication must
// never be retried after a failed or ambiguous SQLite write.
func (s *Service) retryStorage(ctx context.Context, write func() error) error {
	for delay := 25 * time.Millisecond; ; delay = min(delay*2, 5*time.Second) {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := write()
		if err == nil || errors.Is(err, store.ErrTerminal) || errors.Is(err, store.ErrNotFound) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

func (s *Service) runJobImage(ctx context.Context, job store.Job, active *activeJob, index int, prompt string, jobImages []string, jobImagesErr error) {
	if err := s.Store.StartImageRun(ctx, job.JobID, index, s.now()); err != nil {
		s.finishImageError(ctx, job.JobID, index)
		return
	}
	logutil.Printf("image started job_id=%s image_index=%d", job.JobID, index)
	s.publish(notify.Event{Type: "image.started", JobID: job.JobID, Index: index, Status: "running"})
	if jobImagesErr != nil {
		s.finishImageError(ctx, job.JobID, index)
		return
	}
	attempts := s.maxAttempts()
	for attempt := 1; attempt <= attempts; attempt++ {
		attemptStarted := s.now()
		if err := s.Store.StartImageAttempt(ctx, job.JobID, index, attempt, attemptStarted); err != nil {
			s.finishImageError(ctx, job.JobID, index)
			return
		}
		logutil.Printf("image attempt started job_id=%s image_index=%d attempt=%d", job.JobID, index, attempt)
		if active.checkStart(ctx) != nil {
			s.cancelImage(job.JobID, index)
			return
		}
		generated, err := s.Generator.Generate(ctx, backend.GenerateRequest{
			CheckStart:   active.checkStart,
			StartProcess: active.startProcess,
			Prompt:       prompt,
			Images:       jobImages,
			JobID:        job.JobID,
			ImageIndex:   index,
			Attempt:      attempt,
			RecordPhase: func(phase string, occurredAt time.Time, detail string) {
				if phase == store.UsagePhase {
					return // only a committed image can supply accounting data
				}
				s.recordImageAttemptPhase(job.JobID, index, attempt, attemptStarted, phase, occurredAt, detail)
			},
		})
		finishedAt := s.now()
		if err == nil {
			if ctx.Err() != nil {
				backend.PreserveDeliveries(ctx)
				s.finishCancelledImageAttempt(job.JobID, index, attempt, finishedAt, tailString(ctx.Err().Error(), 2000))
				return
			}
			if err := s.saveGeneratedImage(ctx, job.JobID, index, attempt, attemptStarted, finishedAt, generated); err != nil {
				backend.PreserveDeliveries(ctx)
				s.finishImageError(ctx, job.JobID, index)
				return
			}
			// A slow commit or a lost acknowledgement can outlive the file.
			// Correct the committed row before publishing or counting it.
			if files.DeliveryChanged(generated.Path) {
				backend.PreserveDeliveries(ctx)
				lifetime := s.Store.Lifetime()
				if err := s.retryStorage(lifetime, func() error {
					return s.Store.InvalidateDelivery(lifetime, job.JobID, index, generated.Path)
				}); err == nil {
					s.publishImageFailure(job.JobID, index)
				}
				return
			}
			active.confirmed[index-1].Store(true)
			logutil.Printf("image attempt succeeded job_id=%s image_index=%d attempt=%d path=%s", job.JobID, index, attempt, generated.Path)
			logutil.Printf("image completed job_id=%s image_index=%d path=%s", job.JobID, index, generated.Path)
			event := map[string]any{"status": "done", "path": generated.Path, "uri": generated.URI}
			if generated.Usage != nil {
				event["usage"] = generated.Usage
			}
			payload, _ := json.Marshal(event)
			s.publish(notify.Event{Type: "image.completed", JobID: job.JobID, Index: index, Status: "done", Path: generated.Path, Payload: payload})
			return
		}
		lastError := tailString(err.Error(), 2000)
		if ctx.Err() != nil {
			s.finishCancelledImageAttempt(job.JobID, index, attempt, finishedAt, lastError)
			return
		}
		if !s.finishFailedImageAttempt(ctx, job.JobID, index, attempt, finishedAt, lastError) {
			return
		}
		if !backend.Retryable(err) {
			attempts = attempt
			break
		}
		if attempt < attempts {
			delay := s.retryDelay(attempt)
			logutil.Printf("image retry scheduled job_id=%s image_index=%d next_attempt=%d delay=%s", job.JobID, index, attempt+1, delay)
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				// No new request was made during the delay.
				s.cancelImage(job.JobID, index)
				return
			}
		}
	}
	logutil.Warnf("final image failed job_id=%s image_index=%d attempts=%d", job.JobID, index, attempts)
	s.finishImageError(ctx, job.JobID, index)
}

func (s *Service) saveGeneratedImage(ctx context.Context, id string, index, attempt int, startedAt, finishedAt time.Time, generated backend.GenerateResult) error {
	var usage *store.UsageReceipt
	if generated.Usage != nil {
		detail, err := json.Marshal(generated.Usage)
		if err != nil {
			return err
		}
		usage = &store.UsageReceipt{Detail: string(detail), ElapsedMS: max(int64(0), finishedAt.Sub(startedAt).Milliseconds())}
	}
	retrying := false
	return s.retryStorage(ctx, func() error {
		if retrying && !files.ValidImageFile(generated.Path) {
			return store.ErrTerminal
		}
		retrying = true
		err := s.Store.FinishImageAttempt(ctx, id, index, attempt, "done", finishedAt, generated.Path, generated.URI, "", tailString(generated.RawOutput, 2000), "", usage)
		if err == nil {
			return nil
		}
		// Cancellation can discard the acknowledgement of a committed
		// result. Keep verifying that commit even after dispatch stops.
		var images []store.JobImage
		lifetime := s.Store.Lifetime()
		if readErr := s.retryStorage(lifetime, func() error {
			var readErr error
			_, images, readErr = s.Store.GetJob(lifetime, id)
			return readErr
		}); readErr != nil {
			return readErr
		}
		for _, image := range images {
			if image.ImageIndex != index {
				continue
			}
			if image.Status == "done" && image.Path == generated.Path && image.URI == generated.URI &&
				(usage == nil || image.UsageJSON == usage.Detail) {
				return nil
			}
			if image.Status != "running" {
				return store.ErrTerminal
			}
			return err
		}
		return store.ErrNotFound
	})
}

func (s *Service) finishFailedImageAttempt(ctx context.Context, jobID string, index int, attempt int, finishedAt time.Time, lastError string) bool {
	if err := s.Store.FinishImageAttempt(context.Background(), jobID, index, attempt, "failed", finishedAt, "", "", lastError, "", "", nil); err != nil {
		s.finishImageError(ctx, jobID, index)
		return false
	}
	logutil.Warnf("image attempt failed job_id=%s image_index=%d attempt=%d error_len=%d", jobID, index, attempt, len(lastError))
	return true
}

func (s *Service) finishCancelledImageAttempt(jobID string, index int, attempt int, finishedAt time.Time, lastError string) {
	if err := s.Store.FinishImageAttempt(context.Background(), jobID, index, attempt, "cancelled", finishedAt, "", "", lastError, "", "", nil); err != nil {
		s.cancelImage(jobID, index)
		return
	}
	logutil.Printf("image attempt cancelled job_id=%s image_index=%d attempt=%d", jobID, index, attempt)
	s.cancelImage(jobID, index)
}

func (s *Service) recordImageAttemptPhase(jobID string, index int, attempt int, attemptStarted time.Time, phase string, occurredAt time.Time, detail string) {
	elapsedMS := max(int64(0), occurredAt.Sub(attemptStarted).Milliseconds())
	if err := s.Store.RecordImageAttemptPhase(context.Background(), jobID, index, attempt, phase, occurredAt, elapsedMS, tailString(detail, 500)); err != nil {
		logutil.Warnf("codex phase record failed job_id=%s image_index=%d attempt=%d phase=%s error_len=%d", jobID, index, attempt, phase, len(err.Error()))
		return
	}
	logutil.Printf("codex phase job_id=%s image_index=%d attempt=%d phase=%s elapsed_ms=%d", jobID, index, attempt, phase, elapsedMS)
}

func (s *Service) finishJob(job store.Job, active *activeJob, stopped bool) error {
	ctx := s.Store.Lifetime()
	latest, images, err := s.Store.GetJob(ctx, job.JobID)
	if err != nil {
		return err
	}
	if latest.Status == "cancelled" {
		s.publishCancellation(job.JobID, active)
		return nil
	}
	completed := 0
	var interrupted bool
	for _, image := range images {
		switch image.Status {
		case "done":
			completed++
		case "queued", "running", "cancelled":
			interrupted = true
		}
	}
	status := "failed"
	if stopped && interrupted {
		status = "cancelled"
	} else if completed == job.EffectiveCount {
		status = "completed"
	} else if completed > 0 {
		status = "partial_success"
	}
	switch latest.Status {
	case "running", "queued":
		if err := s.Store.UpdateJobStatus(ctx, job.JobID, status); err != nil {
			if errors.Is(err, store.ErrTerminal) {
				// Another transaction finished first. Re-read its result.
				return errors.New("job finalized concurrently")
			}
			return err
		}
	case status:
		// A previous commit succeeded but its acknowledgement was lost.
	default:
		return nil
	}
	if status == "cancelled" {
		s.publishCancellation(job.JobID, active)
		return nil
	}
	logutil.Printf("job %s job_id=%s completed=%d count=%d", status, job.JobID, completed, job.EffectiveCount)
	payload, _ := json.Marshal(map[string]any{"status": status, "completed": completed, "count": job.EffectiveCount})
	s.publish(notify.Event{Type: "job." + status, JobID: job.JobID, Status: status, Payload: payload})
	return nil
}

func (s *Service) GetJob(jobID string) (api.JobStatus, error) {
	// Capture the owner before reading SQLite. A worker may finish a
	// correction and leave the active map while we read an older snapshot.
	active := s.activeJob(jobID)
	job, images, err := s.Store.GetJob(context.Background(), jobID)
	if errors.Is(err, store.ErrNotFound) {
		return api.JobStatus{}, api.ErrNotFound
	}
	if err != nil {
		return api.JobStatus{}, err
	}
	status := api.JobStatus{JobID: job.JobID, Status: job.Status, Count: job.EffectiveCount}
	for _, image := range images {
		// A receipt may be visible before the worker verifies the file.
		// Cancellation is terminal, so a client may never poll again. Check
		// any such result now instead of hiding a committed delivery.
		if active != nil && image.Status == "done" && !active.imageConfirmed(image.ImageIndex) {
			if job.Status != "cancelled" {
				image.Status = "running"
			} else if files.DeliveryChanged(image.Path) {
				image.Status = "failed"
			}
		}
		item := api.JobImage{Index: image.ImageIndex, Status: image.Status}
		if image.Status == "done" {
			item.Path, item.URI = image.Path, image.URI
		}
		if image.UsageJSON != "" && image.Status == "done" {
			item.Usage = result.ParseImageUsage([]byte(image.UsageJSON))
		}
		status.Images = append(status.Images, item)
		if image.Status == "done" {
			status.Completed++
		}
		if image.Status == "failed" || image.Status == "cancelled" {
			status.Failed++
		}
	}
	return status, nil
}

func (s *Service) ListJobs(limit int) ([]api.JobSummary, error) {
	jobs, err := s.Store.ListJobs(context.Background(), limit)
	if err != nil {
		return nil, err
	}
	var result []api.JobSummary
	for _, job := range jobs {
		result = append(result, api.JobSummary{JobID: job.JobID, Status: job.Status, Count: job.EffectiveCount})
	}
	return result, nil
}

func (s *Service) CancelJob(jobID string) error {
	active := s.activeJob(jobID)
	var err error
	if active == nil {
		err = s.Store.CancelInterruptedJob(context.Background(), jobID)
	} else {
		active.mu.Lock()
		err = s.Store.CancelJob(context.Background(), jobID)
		// Check for a committed cancellation before releasing the launch gate.
		if err != nil && !errors.Is(err, store.ErrAlreadyCancelled) && !errors.Is(err, store.ErrTerminal) && !errors.Is(err, store.ErrNotFound) {
			ctx, stop := context.WithTimeout(s.Store.Lifetime(), time.Second)
			var j store.Job
			readErr := s.retryStorage(ctx, func() error {
				var readErr error
				j, _, readErr = s.Store.GetJob(ctx, jobID)
				return readErr
			})
			stop()
			if readErr == nil && j.Status == "cancelled" {
				err = nil
			} else {
				// Stop dispatch even if the cancel transaction did not commit.
				// The worker will finish the job once storage is available.
				active.cancel()
			}
		}
		if err == nil || errors.Is(err, store.ErrAlreadyCancelled) {
			active.cancel()
		}
		active.mu.Unlock()
	}
	switch {
	case errors.Is(err, store.ErrAlreadyCancelled):
		return nil
	case errors.Is(err, store.ErrNotFound):
		return api.ErrNotFound
	case errors.Is(err, store.ErrTerminal):
		return api.ErrJobFinished
	case err != nil:
		return err
	}
	s.publishCancellation(jobID, active)
	return nil
}

func (s *Service) publishCancellation(jobID string, active *activeJob) {
	publish := func() {
		logutil.Printf("job cancelled job_id=%s", jobID)
		s.publish(notify.Event{Type: "job.cancelled", JobID: jobID, Status: "cancelled"})
	}
	if active != nil {
		// The request and worker can independently observe the same commit.
		active.cancelEvent.Do(publish)
	} else {
		publish()
	}
}
