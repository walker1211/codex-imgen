package backend

import "context"

const defaultQueuedGeneratorConcurrency = 10

type queuedGenerator struct {
	generator Generator
	sem       chan struct{}
}

func NewQueuedGenerator(generator Generator, maxConcurrency int) Generator {
	if maxConcurrency <= 0 {
		maxConcurrency = defaultQueuedGeneratorConcurrency
	}
	return queuedGenerator{
		generator: generator,
		sem:       make(chan struct{}, maxConcurrency),
	}
}

func (g queuedGenerator) protectInputs(ctx context.Context, images []string) error {
	return ProtectBatchInputs(ctx, g.generator, images)
}

func (g queuedGenerator) Generate(ctx context.Context, req GenerateRequest) (GenerateResult, error) {
	select {
	case g.sem <- struct{}{}:
	case <-ctx.Done():
		return GenerateResult{}, ctx.Err()
	}
	defer func() { <-g.sem }()
	// The job may be committing a cancellation while waiting for the slot.
	if req.CheckStart != nil {
		if err := req.CheckStart(ctx); err != nil {
			return GenerateResult{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return GenerateResult{}, err
	}
	return g.generator.Generate(ctx, req)
}
