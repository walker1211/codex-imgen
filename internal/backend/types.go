package backend

import (
	"context"
	"errors"
	"time"

	"github.com/walker1211/codex-imgen/internal/result"
)

// ErrNoRetry marks failures after generation where replay could duplicate an image.
var ErrNoRetry = errors.New("do not retry generation")

func Retryable(err error) bool {
	return !errors.Is(err, ErrNoRetry) && !errors.Is(err, ErrImagesAPI) && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled)
}

type PhaseRecorder func(phase string, occurredAt time.Time, detail string)

type GenerateRequest struct {
	Prompt       string
	Images       []string
	Mask         string
	Model        string
	CWD          string
	JobID        string
	ImageIndex   int
	Attempt      int
	CheckStart   func(context.Context) error
	StartProcess func(context.Context, func() error) error
	RecordPhase  PhaseRecorder
}

type GenerateResult struct {
	Usage     *result.ImageUsage
	Path      string
	URI       string
	MIME      string
	RawOutput string
}

type Generator interface {
	Generate(context.Context, GenerateRequest) (GenerateResult, error)
}
