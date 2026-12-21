package store

import "time"

type Job struct {
	JobID                string
	Prompt               string
	ImagesJSON           string
	RequestedCount       int
	EffectiveCount       int
	RequestedConcurrency int
	EffectiveConcurrency int
	Status               string
	NotificationStatus   string
}

const UsagePhase = "images_api.usage"

type JobImage struct {
	UsageJSON  string
	JobID      string
	ImageIndex int
	Status     string
	Path       string
	URI        string
	LastError  string
	StartedAt  time.Time
}

type JobImageAttempt struct {
	JobID      string
	ImageIndex int
	Attempt    int
	Status     string
	StartedAt  time.Time
	FinishedAt time.Time
	DurationMS int64
	Path       string
	URI        string
	LastError  string
	StdoutTail string
	StderrTail string
}

type JobImageAttemptPhase struct {
	JobID        string
	ImageIndex   int
	Attempt      int
	Phase        string
	OccurredAtMS int64
	ElapsedMS    int64
	Detail       string
}

type JobEvent struct {
	JobID     string
	EventType string
}
