package cli

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/codex"
	"github.com/walker1211/codex-imgen/internal/result"
)

type LocalEngine struct {
	PreservePaidResults bool
	Generator           backend.Generator
	Prefix              string
	Prelude             string
	MaxAttempts         int
	RetryDelays         []time.Duration
}

func (e LocalEngine) RunSync(ctx context.Context, req SyncRequest) (result.Result, error) {
	if err := validateSyncLimits(req.Count, req.Concurrency); err != nil {
		return result.Result{}, err
	}
	ctx, finishBatch := backend.WithDeliveryBatch(ctx)
	defer finishBatch()
	inputs := req.Images
	if req.Mask != "" {
		inputs = append(append([]string(nil), inputs...), req.Mask)
	}
	if err := backend.ProtectBatchInputs(ctx, e.Generator, inputs); err != nil {
		if ctx.Err() != nil {
			return result.Result{}, ctx.Err()
		}
		return result.Result{}, errors.New("reference protection failed")
	}
	if req.Count == 0 {
		req.Count = 1
	}
	if req.Concurrency == 0 {
		req.Concurrency = 1
	}
	if req.Concurrency > req.Count {
		req.Concurrency = req.Count
	}

	input := backend.GenerateRequest{Prompt: codex.BuildPrompt(e.Prelude, e.Prefix, req.Prompt), Images: req.Images, Mask: req.Mask}

	images := make([]result.ImageResult, req.Count)
	sem := make(chan struct{}, req.Concurrency)
	errCh := make(chan error, 1)
	dispatch, stop := context.WithCancel(ctx)
	defer stop()
	// Stop scheduling on failure. Already submitted paid requests can still
	// produce usable results, so let those finish under the caller's context.
	requestCtx := dispatch
	if e.PreservePaidResults {
		requestCtx = ctx
	}
	var wg sync.WaitGroup
	for i := range req.Count {
		select {
		case sem <- struct{}{}:
		case <-dispatch.Done():
			break
		}
		if dispatch.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-sem }()
			generated, err := e.generateWithRetry(requestCtx, input)
			if err != nil {
				images[i] = result.ImageResult{Index: i + 1, Status: "failed", Error: err.Error()}
				select {
				case errCh <- err:
					stop()
				default:
				}
				return
			}
			images[i] = result.ImageResult{Index: i + 1, Status: "done", Path: generated.Path, URI: generated.URI, Usage: generated.Usage}
		})
	}
	wg.Wait()
	select {
	case err := <-errCh:
		// A previous image may already have been delivered and its
		// verified source cleaned up, including on the Codex backend.
		res := result.Result{Status: "failed", Count: req.Count, Images: images, Error: err.Error()}
		for i := range images {
			switch images[i].Status {
			case "done":
				res.Completed++
			case "failed":
				res.Failed++
			default:
				images[i] = result.ImageResult{Index: i + 1, Status: "cancelled"}
			}
		}
		if res.Completed > 0 {
			res.Status = "partial_success"
		}
		return res, err
	default:
		if ctx.Err() != nil {
			return result.Result{}, ctx.Err()
		}
	}
	return result.Result{OK: true, Prompt: req.Prompt, Status: "completed", Count: req.Count, Completed: len(images), Images: images}, nil
}

func (e LocalEngine) generateWithRetry(ctx context.Context, input backend.GenerateRequest) (backend.GenerateResult, error) {
	attempts := e.maxAttempts()
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		input.Attempt = attempt
		generated, err := e.Generator.Generate(ctx, input)
		if err == nil {
			return generated, nil
		}
		lastErr = err
		if attempt >= attempts || !backend.Retryable(err) {
			break
		}
		delay := e.retryDelay(attempt)
		if delay <= 0 {
			continue
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return backend.GenerateResult{}, ctx.Err()
		}
	}
	return backend.GenerateResult{}, lastErr
}

func (e LocalEngine) maxAttempts() int {
	if e.MaxAttempts > 0 {
		return e.MaxAttempts
	}
	return 1
}

func (e LocalEngine) retryDelay(attempt int) time.Duration {
	delays := e.RetryDelays
	if len(delays) == 0 {
		delays = []time.Duration{5 * time.Second, 15 * time.Second}
	}
	if attempt <= 0 {
		return delays[0]
	}
	index := attempt - 1
	if index >= len(delays) {
		index = len(delays) - 1
	}
	return delays[index]
}
