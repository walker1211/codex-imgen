package service

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/walker1211/codex-imgen/internal/api"
	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/result"
	"github.com/walker1211/codex-imgen/internal/store"
)

type usageGenerator struct{}

func (usageGenerator) Generate(_ context.Context, req backend.GenerateRequest) (backend.GenerateResult, error) {
	return backend.GenerateResult{Path: "generated.png", Usage: &result.ImageUsage{TotalTokens: int64(req.ImageIndex) + 50, InputDetails: &result.TokenDetails{ImageTokens: 42}}}, nil
}

func TestImagesAPIUsageSurvivesJobLookup(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := Service{Store: db, Generator: usageGenerator{}, MaxAttempts: 1}
	created, err := svc.CreateJob(api.CreateJobRequest{Prompt: "boat", Count: 2, Concurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	waitForJobStatus(t, &svc, created.JobID, "completed")
	status, err := (&Service{Store: db}).GetJob(created.JobID)
	if err != nil || len(status.Images) != 2 {
		t.Fatal("missing job")
	}
	for _, item := range status.Images {
		if item.Usage == nil || item.Usage.TotalTokens != int64(item.Index)+50 || item.Usage.InputDetails.ImageTokens != 42 {
			t.Fatal("missing image counters")
		}
	}
}
