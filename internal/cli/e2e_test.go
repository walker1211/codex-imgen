package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	api "github.com/walker1211/codex-imgen/internal/api"
	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/result"
	"github.com/walker1211/codex-imgen/internal/service"
	"github.com/walker1211/codex-imgen/internal/store"
)

type e2eGenerator struct{ ready <-chan struct{} }

func (g e2eGenerator) Generate(ctx context.Context, req backend.GenerateRequest) (backend.GenerateResult, error) {
	select {
	case <-g.ready:
	case <-ctx.Done():
		return backend.GenerateResult{}, ctx.Err()
	}
	return backend.GenerateResult{Path: "/tmp/test.png", URI: "file:///tmp/test.png"}, nil
}

type delayedFirstStatus struct {
	*Client
	afterRead func()
}

func (c delayedFirstStatus) GetJob(ctx context.Context, id string) (api.JobStatus, error) {
	job, err := c.Client.GetJob(ctx, id)
	c.afterRead()
	return job, err
}

func TestCLIEndToEndServiceCommands(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "imgen.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}
	defer st.Close()

	ready := make(chan struct{})
	release := sync.OnceFunc(func() { close(ready) })
	defer release()
	svc := &service.Service{Store: st, Generator: e2eGenerator{ready}, PromptPrefix: "$imagegen", DefaultJobConcurrency: 1, MaxJobConcurrency: 10, MaxCountPerJob: 10}
	handler := api.NewServer(svc)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen returned error: %v", err)
	}
	defer ln.Close()
	server := &http.Server{Handler: handler}
	go server.Serve(ln)
	defer server.Close()

	baseURL := "http://" + ln.Addr().String()
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	client := &Client{BaseURL: baseURL}
	app := App{Stdout: stdout, Stderr: stderr, Client: client}

	code := app.Run(context.Background(), []string{"submit", "--count", "4", "draw a dragon"})
	if code != 0 {
		t.Fatalf("submit code = %d", code)
	}
	jobID := strings.TrimSpace(stdout.String())
	if jobID == "" {
		t.Fatal("expected job id")
	}

	deadline := time.Now().Add(10 * time.Second)
	// Deliver the first, unfinished status only after the DB has advanced.
	// Polling must inspect completion and paths in the same CLI response.
	app.Client = delayedFirstStatus{client, sync.OnceFunc(func() {
		release()
		for svc.Active(jobID) && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
	})}
	for {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for CLI completion")
		}
		stdout.Reset()
		stderr.Reset()
		code = app.Run(t.Context(), []string{"status", "--json", jobID})
		if code != 0 {
			t.Fatalf("status code = %d stderr=%q", code, stderr.String())
		}
		var status result.Result
		if err := json.Unmarshal(stdout.Bytes(), &status); err != nil || !status.OK || status.JobID != jobID {
			t.Fatal("invalid CLI status response")
		}
		if status.Status == "completed" {
			if status.Count != 4 || status.Completed != 4 || status.Failed != 0 || len(status.Images) != 4 {
				t.Fatal("incomplete result in completed status")
			}
			for _, img := range status.Images {
				if img.Status != "done" || img.Path != "/tmp/test.png" {
					t.Fatal("missing completed image in status")
				}
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	stdout.Reset()
	code = app.Run(context.Background(), []string{"list"})
	if code != 0 || !strings.Contains(stdout.String(), jobID) {
		t.Fatalf("list output = %q", stdout.String())
	}

	stdout.Reset()
	code = app.Run(context.Background(), []string{"cancel", jobID})
	if code == 0 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "already finished") {
		t.Fatal("completed job cancellation succeeded")
	}
	job, images, err := st.GetJob(t.Context(), jobID)
	if err != nil || job.RequestedConcurrency != 0 || job.EffectiveConcurrency != 1 || job.Status != "completed" || len(images) != 4 {
		t.Fatal("service defaults or terminal state changed")
	}
	for _, item := range images {
		if item.Status != "done" {
			t.Fatal("completed image changed")
		}
	}
}
