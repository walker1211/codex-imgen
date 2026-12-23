package backend

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/walker1211/codex-imgen/internal/codex"
	"github.com/walker1211/codex-imgen/internal/parser"
)

type CommandRunner interface {
	Run(context.Context, codex.Request) (codex.RunResult, error)
}

type BuiltinCodex struct {
	Command                string
	Model                  string
	ReasoningEffort        string
	CWD                    string
	Timeout                time.Duration
	DeliveryDir            string
	DeliveryMaxFiles       int
	CleanupSourceThreadDir bool
	CodexHome              string
	Runner                 CommandRunner
}

func (b BuiltinCodex) protectInputs(ctx context.Context, images []string) error {
	batch, _ := ctx.Value(deliveryBatchKey{}).(*deliveryBatch)
	if batch == nil {
		return errors.New("missing delivery batch")
	}
	return batch.protectReferences(ctx, b.CWD, images)
}

func (b BuiltinCodex) Generate(ctx context.Context, req GenerateRequest) (GenerateResult, error) {
	args := []string{"exec", "--json"}
	if b.ReasoningEffort != "" {
		args = append(args, "--config", "model_reasoning_effort="+strconv.Quote(b.ReasoningEffort))
	}
	model := req.Model
	if model == "" {
		model = b.Model
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	cwd := req.CWD
	if cwd == "" {
		cwd = b.CWD
	}
	if cwd != "" {
		args = append(args, "--cd", cwd)
	}
	batch, _ := ctx.Value(deliveryBatchKey{}).(*deliveryBatch)
	if batch == nil {
		batch = newDeliveryBatch()
		defer batch.finish()
	}
	inputs := req.Images
	if len(batch.frameInputs) != 0 {
		inputs = append(append([]string(nil), batch.frameInputs...), req.Images...)
	}
	if err := batch.protectReferences(ctx, cwd, inputs); err != nil {
		return GenerateResult{}, fmt.Errorf("%w: codex reference protection failed", ErrNoRetry)
	}
	for _, image := range req.Images {
		path, err := batch.reference(batch.localInput(cwd, image)).codexInput(ctx)
		if err != nil {
			return GenerateResult{}, fmt.Errorf("%w: codex reference unavailable", ErrNoRetry)
		}
		args = append(args, "--image", path)
	}
	args = append(args, "--", req.Prompt)
	runner := b.Runner
	if runner == nil {
		runner = codex.Runner{}
	}
	window := beginRecovery(b.codexHome())
	if window.handle == nil {
		return GenerateResult{}, fmt.Errorf("%w: codex output directory unavailable", ErrNoRetry)
	}
	defer window.handle.Close()
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	var early atomic.Pointer[verifiedImage]
	result, err := runner.Run(runCtx, codex.Request{
		CheckImage: func(threadID string) bool {
			// Give Codex time to finish its normal response and usage reporting.
			detected, ok := window.completedPNG(threadID, 3*time.Second)
			if !ok {
				return false
			}
			detected.data = nil // Re-read the final bytes after the child exits.
			early.CompareAndSwap(nil, &detected)
			stop()
			return true
		},
		StartProcess: req.StartProcess,
		Command:      b.command(),
		Args:         args,
		Env:          codexEnvironment(),
		Timeout:      b.timeout(),
		CodexHome:    b.codexHome(),
		RecordPhase:  codex.PhaseRecorder(req.RecordPhase),
	})
	if ctx.Err() == context.Canceled {
		return GenerateResult{}, ctx.Err()
	}
	thread, _ := parser.OutputThread(result.Stdout)
	var image verifiedImage
	var ok bool
	if runCtx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
		// Recheck after the process has stopped, including files completed just before timeout.
		image, ok = window.completedPNG(thread, 0)
		if detected := early.Load(); ok && detected != nil && (!os.SameFile(detected.thread, image.thread) || !os.SameFile(detected.info, image.info)) {
			return GenerateResult{}, fmt.Errorf("%w: image changed before delivery", ErrNoRetry)
		}
		if !ok {
			if errors.Is(err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded {
				return GenerateResult{}, fmt.Errorf("codex exec: %w; check generated images before retrying", context.DeadlineExceeded)
			}
			return GenerateResult{}, fmt.Errorf("%w: image changed before delivery", ErrNoRetry)
		}
		if req.RecordPhase != nil {
			req.RecordPhase("image.recovered", time.Now(), "")
		}
	} else if err != nil {
		// Missing output is not evidence that Codex never submitted a request.
		// Only return the safe sentinel, never a runner's raw error or output.
		if errors.Is(err, codex.ErrStartFailed) {
			return GenerateResult{}, codex.ErrStartFailed
		}
		return GenerateResult{}, fmt.Errorf("%w: codex execution failed", ErrNoRetry)
	} else {
		if req.RecordPhase != nil {
			req.RecordPhase("parser.started", time.Now(), "")
		}
		candidate, parseErr := parser.ExtractImageResult(result.Stdout, b.codexHome())
		if parseErr == nil {
			image, ok = window.completedImage(filepath.Base(filepath.Dir(candidate.Path)), 0, false)
		}
		if !ok || image.Path != candidate.Path {
			if req.RecordPhase != nil {
				req.RecordPhase("parser.failed", time.Now(), "")
			}
			return GenerateResult{}, fmt.Errorf("%w: codex output requires one valid new image", ErrNoRetry)
		}
		if req.RecordPhase != nil {
			req.RecordPhase("parser.completed", time.Now(), "path_len="+strconv.Itoa(len(image.Path)))
		}
	}
	if ctx.Err() == context.Canceled {
		return GenerateResult{}, ctx.Err()
	}
	mime := http.DetectContentType(image.data)
	if b.DeliveryDir == "" {
		if !image.matchesSource() {
			return GenerateResult{}, fmt.Errorf("%w: source image changed", ErrNoRetry)
		}
		return GenerateResult{Path: image.Path, URI: image.URI, MIME: mime}, nil
	}
	path, err := batch.writeDeliveryImage(b.DeliveryDir, b.DeliveryMaxFiles, image)
	if err != nil {
		return GenerateResult{}, fmt.Errorf("%w: codex image delivery failed", ErrNoRetry)
	}
	copyInfo := verifiedCopy(path, image.data)
	if copyInfo == nil {
		return GenerateResult{}, fmt.Errorf("%w: codex image delivery failed", ErrNoRetry)
	}
	// A bare Saved-to URI never authorizes source removal.
	if b.CleanupSourceThreadDir && thread != "" {
		if err := image.cleanup(path, copyInfo); err != nil {
			return GenerateResult{}, fmt.Errorf("%w: codex source cleanup failed", ErrNoRetry)
		}
	}
	return GenerateResult{Path: path, URI: (&url.URL{Scheme: "file", Path: path}).String(), MIME: mime}, nil
}

func codexEnvironment() []string {
	env := os.Environ()
	out := env[:0]
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(name) {
		case "IMGEN_OPENAI_API_KEY", "IMGEN_RELAY_API_KEY", "IMGEN_RELAY_BASE_URL", "IMGEN_SERVICE_TOKEN":
			continue
		}
		out = append(out, entry)
	}
	return out
}

func (b BuiltinCodex) command() string {
	if b.Command != "" {
		return b.Command
	}
	return "codex"
}

func (b BuiltinCodex) codexHome() string {
	if b.CodexHome != "" {
		return b.CodexHome
	}
	home, _ := os.UserHomeDir()
	return home + "/.codex"
}

func (b BuiltinCodex) timeout() time.Duration {
	if b.Timeout > 0 {
		return b.Timeout
	}
	return 90 * time.Second
}
