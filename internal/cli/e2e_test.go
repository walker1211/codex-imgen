package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	api "github.com/walker1211/codex-imgen/internal/api"
	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/result"
	"github.com/walker1211/codex-imgen/internal/service"
	"github.com/walker1211/codex-imgen/internal/store"
)

type e2eGenerator struct{}

func (e2eGenerator) Generate(ctx context.Context, req backend.GenerateRequest) (backend.GenerateResult, error) {
	return backend.GenerateResult{Path: "/tmp/test.png", URI: "file:///tmp/test.png"}, nil
}

func TestCLIEndToEndServiceCommands(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "imgen.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open returned error: %v", err)
	}
	defer st.Close()

	svc := &service.Service{Store: st, Generator: e2eGenerator{}, PromptPrefix: "$imagegen", DefaultJobConcurrency: 1, MaxJobConcurrency: 10, MaxCountPerJob: 10}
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
	if code == 0 || stdout.Len() != 0 {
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
