package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/result"
	"testing"
)

type paidBatch struct{ calls int }

func (b *paidBatch) Generate(_ context.Context, _ backend.GenerateRequest) (backend.GenerateResult, error) {
	b.calls++
	if b.calls > 1 {
		return backend.GenerateResult{}, backend.ErrImagesAPI
	}
	return backend.GenerateResult{Path: "boat.png", Usage: &result.ImageUsage{TotalTokens: 23}}, nil
}

func TestPaidBatchFailurePreservesCompletedUsage(t *testing.T) {
	g := &paidBatch{}
	var stdout, stderr bytes.Buffer
	app := App{Stdout: &stdout, Stderr: &stderr, Engine: LocalEngine{Generator: g, MaxAttempts: 1, PreservePaidResults: true}}
	code := app.Run(t.Context(), []string{"--json", "--count", "3", "--concurrency", "1", "boat"})
	var res result.Result
	if code != 1 || json.Unmarshal(stdout.Bytes(), &res) != nil || res.OK || res.Status != "partial_success" || res.Completed != 1 || res.Failed != 1 || len(res.Images) != 3 || g.calls != 2 {
		t.Fatal("incorrect batch result")
	}
	if res.Images[0].Path != "boat.png" || res.Images[0].Usage.TotalTokens != 23 || res.Images[1].Status != "failed" || res.Images[2].Status != "cancelled" {
		t.Fatal("missing items")
	}
}
