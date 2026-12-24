package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/codex"
	"github.com/walker1211/codex-imgen/internal/files"
	"github.com/walker1211/codex-imgen/internal/result"
)

type batchRunner struct {
	calls   int
	failure string
	png     []byte
}

func (r *batchRunner) Run(_ context.Context, req codex.Request) (codex.RunResult, error) {
	r.calls++
	thread := fmt.Sprintf("batch-%d", r.calls)
	out := codex.RunResult{Stdout: fmt.Sprintf(`{"type":"thread.started","thread_id":"%s"}`, thread)}
	if r.calls == 2 && r.failure != "" {
		out.Stdout += "\n" + `{"type":"item.completed","item":{"type":"agent_message","text":"private agent output"}}`
		out.Stderr = "private stderr"
		if r.failure == "exit" {
			return out, errors.New("private process error")
		}
		return out, nil
	}
	dir := filepath.Join(req.CodexHome, "generated_images", thread)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return out, err
	}
	return out, os.WriteFile(filepath.Join(dir, "image.png"), r.png, 0600)
}

func TestCodexCLIJSONKeepsBatchFilesAndRedactsProcessData(t *testing.T) {
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewGray(image.Rect(0, 0, 2, 1))); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"success", "exit", "agent"} {
		t.Run(mode, func(t *testing.T) {
			runner := &batchRunner{png: raw.Bytes()}
			if mode != "success" {
				runner.failure = mode
			}
			generator := backend.BuiltinCodex{CodexHome: t.TempDir(), Runner: runner, DeliveryDir: t.TempDir(), DeliveryMaxFiles: 1, CleanupSourceThreadDir: true}
			var out, stderr bytes.Buffer
			app := App{Engine: LocalEngine{Generator: generator, MaxAttempts: 3}, Stdout: &out, Stderr: &stderr}
			code := app.Run(t.Context(), []string{"--json", "--count", "2", "--concurrency", "1", "draw"})
			var res result.Result
			if json.Unmarshal(out.Bytes(), &res) != nil || strings.Contains(out.String()+stderr.String(), "private ") || runner.calls != 2 {
				t.Fatal("invalid JSON, sensitive output or unexpected retry")
			}
			if mode == "success" {
				if code != 0 || !res.OK || res.Completed != 2 || res.Images[0].Path == res.Images[1].Path {
					t.Fatal("incomplete batch")
				}
			} else if code == 0 || res.OK || res.Status != "partial_success" || res.Completed != 1 || res.Failed != 1 {
				t.Fatal("partial result lost")
			}
			for _, item := range res.Images {
				if item.Status == "done" && !files.ValidImageFile(item.Path) {
					t.Fatal("reported image missing or damaged")
				}
			}
		})
	}
}

type deliveryWriter struct {
	beforeWrite func()
	bytes.Buffer
}

func (w *deliveryWriter) Write(data []byte) (int, error) {
	w.beforeWrite()
	return w.Buffer.Write(data)
}

func TestCLIProtectsDeliveriesUntilStdoutWritten(t *testing.T) {
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	for _, failure := range []string{"", "exit"} {
		t.Run("second-"+failure, func(t *testing.T) {
			runner := &batchRunner{png: raw.Bytes(), failure: failure}
			b := backend.BuiltinCodex{CodexHome: t.TempDir(), Runner: runner, DeliveryDir: t.TempDir(), DeliveryMaxFiles: 1, CleanupSourceThreadDir: true}
			out := &deliveryWriter{beforeWrite: func() {
				// Another batch in the same directory prunes while stdout is blocked.
				if _, err := b.Generate(t.Context(), backend.GenerateRequest{}); err != nil {
					t.Fatal(err)
				}
			}}
			app := App{Engine: LocalEngine{Generator: b}, Stdout: out, Stderr: &bytes.Buffer{}}
			code := app.Run(t.Context(), []string{"--json", "--count", "2", "--concurrency", "1", "test"})
			want := 2
			if failure != "" {
				want = 1
			}
			var res result.Result
			if json.Unmarshal(out.Bytes(), &res) != nil || res.Completed != want || (code == 0) != (failure == "") || runner.calls != 3 {
				t.Fatal("unexpected output or missing concurrent prune")
			}
			for _, item := range res.Images {
				if item.Status == "done" && !files.ValidImageFile(item.Path) {
					t.Fatal("output removed before writing results")
				}
			}
			if _, err := b.Generate(t.Context(), backend.GenerateRequest{}); err != nil {
				t.Fatal(err)
			}
			if entries, err := os.ReadDir(b.DeliveryDir); err != nil || len(entries) != 1 {
				t.Fatal("batch protection not released")
			}
		})
	}
}

type conflictingRunner struct {
	*batchRunner
	event string
}

func (r conflictingRunner) Run(ctx context.Context, req codex.Request) (codex.RunResult, error) {
	out, err := r.batchRunner.Run(ctx, req)
	if err != nil {
		return out, err
	}
	out.Stdout = r.event
	return out, errors.New("fake exit")
}

func TestUnknownRunnerFailureAfterGenerationNeverReplays(t *testing.T) {
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{
		"",
		`{"type":"thread.started","thread_id":"original"}` + "\n" + `{"type":"thread.started","thread_id":"different"}`,
		`{"type":"thread.started","thread_id":123}`,
		`{"type":"thread.started","thread_id":"truncated`,
	} {
		r := conflictingRunner{&batchRunner{png: raw.Bytes()}, event}
		b := backend.BuiltinCodex{CodexHome: t.TempDir(), Runner: r, DeliveryDir: t.TempDir(), CleanupSourceThreadDir: true}
		eng := LocalEngine{Generator: b, MaxAttempts: 3, RetryDelays: []time.Duration{0}}
		_, err := eng.RunSync(t.Context(), SyncRequest{Prompt: "test", Count: 1})
		if !errors.Is(err, backend.ErrNoRetry) || r.calls != 1 || !files.ValidImageFile(filepath.Join(b.CodexHome, "generated_images", "batch-1", "image.png")) {
			t.Fatal("ambiguous output was accepted, removed or replayed")
		}
	}
}

type countingCommandRunner struct{ calls int }

func (r *countingCommandRunner) Run(ctx context.Context, req codex.Request) (codex.RunResult, error) {
	r.calls++
	return (codex.Runner{}).Run(ctx, req)
}

func TestCodexStartupFailureCanRetry(t *testing.T) {
	r := &countingCommandRunner{}
	home := t.TempDir()
	b := backend.BuiltinCodex{Command: filepath.Join(home, "missing-private-command"), CodexHome: home, Runner: r}
	eng := LocalEngine{Generator: b, MaxAttempts: 3, RetryDelays: []time.Duration{0}}
	res, err := eng.RunSync(t.Context(), SyncRequest{Prompt: "test", Count: 1})
	if !errors.Is(err, codex.ErrStartFailed) || r.calls != 3 || res.OK || strings.Contains(res.Error, "private") {
		t.Fatal("expected three sanitized startup failures")
	}
}

func TestCodexNonzeroExitAfterWritingImageNeverReplays(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, output string }{
		{"silent", ""},
		{"completed", `echo '{"type":"turn.completed"}'`},
		{"uri", `echo "file://$dir/image.png"`},
		{"stderr", `echo "Saved to: file://$dir/image.png" >&2`},
		{"conflicting", `echo '{"type":"thread.started","thread_id":"current"}'
echo '{"type":"thread.started","thread_id":"other"}'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "sample.png"), raw.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			script := filepath.Join(home, "fake-codex")
			body := `#!/bin/sh
set -eu
echo attempt >> "$CODEX_HOME/calls"
dir="$CODEX_HOME/generated_images/current"
mkdir -p "$dir"
cp "$CODEX_HOME/sample.png" "$dir/image.png"
` + tc.output + "\nexit 9\n"
			if err := os.WriteFile(script, []byte(body), 0700); err != nil {
				t.Fatal(err)
			}
			b := backend.BuiltinCodex{Command: script, CodexHome: home, DeliveryDir: t.TempDir(), CleanupSourceThreadDir: true}
			eng := LocalEngine{Generator: b, MaxAttempts: 3, RetryDelays: []time.Duration{0}}
			res, err := eng.RunSync(t.Context(), SyncRequest{Prompt: "test", Count: 1})
			calls, readErr := os.ReadFile(filepath.Join(home, "calls"))
			if readErr != nil || string(calls) != "attempt\n" || !errors.Is(err, backend.ErrNoRetry) || res.OK || strings.Contains(res.Error, home) {
				t.Fatalf("expected a single non-retryable, sanitized failure, saw %d attempts", bytes.Count(calls, []byte("attempt")))
			}
			if !files.ValidImageFile(filepath.Join(home, "generated_images", "current", "image.png")) {
				t.Fatal("unconfirmed source image removed")
			}
		})
	}
}

func TestOutputFailurePreservesOnlyCopyAcrossLaterPruning(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 2, 1))); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--json", "fixture"}, {"fixture"}, {"--count", "2", "--concurrency", "1", "fixture"}, {"--json", "--count", "2", "--concurrency", "1", "fixture"}} {
		runner := &batchRunner{png: buf.Bytes()}
		if len(args) > 2 {
			runner.failure = "exit"
		}
		b := backend.BuiltinCodex{CodexHome: t.TempDir(), DeliveryDir: t.TempDir(), DeliveryMaxFiles: 1, CleanupSourceThreadDir: true, Runner: runner}
		app := App{Engine: LocalEngine{Generator: b}, Stdout: failingWriter{}, Stderr: &bytes.Buffer{}}
		if app.Run(t.Context(), args) == 0 {
			t.Fatal("write failure reported as success")
		}
		first, err := filepath.Glob(filepath.Join(b.DeliveryDir, "*.png"))
		if err != nil || len(first) != 1 {
			t.Fatal("unexpected delivery")
		}
		if _, err := b.Generate(t.Context(), backend.GenerateRequest{}); err != nil {
			t.Fatal(err)
		}
		if !files.ValidImageFile(first[0]) {
			t.Fatal("lost unreported delivery")
		}
	}
}
