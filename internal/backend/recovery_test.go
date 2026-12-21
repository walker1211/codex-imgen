package backend

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/walker1211/codex-imgen/internal/codex"
)

func TestCodexHangingAfterWritingPNG(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	home := t.TempDir()
	data := samplePNG(t)
	if err := os.WriteFile(filepath.Join(home, "source.png"), data, 0600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(home, "fake-codex")
	const body = `#!/bin/sh
set -eu
printf '%s\n' '{"type":"thread.started","thread_id":"current"}' '{"type":"turn.started"}'
dir="$CODEX_HOME/generated_images/current"
mkdir -p "$dir"
cp "$CODEX_HOME/source.png" "$dir/ig_test.png"
exec 1>&- 2>&-
exec sleep 15
`
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	b := BuiltinCodex{Command: script, CodexHome: home, Timeout: 10 * time.Second, DeliveryDir: t.TempDir(), CleanupSourceThreadDir: true}
	var recovered bool
	start := time.Now()
	got, err := b.Generate(t.Context(), GenerateRequest{RecordPhase: func(phase string, _ time.Time, _ string) {
		if phase == "image.recovered" {
			recovered = true
		}
	}})
	if err != nil || !recovered || time.Since(start) > 8*time.Second {
		t.Fatalf("late or missing delivery: %v, recovered=%t", err, recovered)
	}
	if delivered, err := os.ReadFile(got.Path); err != nil || !bytes.Equal(data, delivered) {
		t.Fatal("incorrect delivery")
	}
	if _, err := os.Stat(filepath.Join(home, "generated_images", "current")); !os.IsNotExist(err) {
		t.Fatal("source cleanup did not run")
	}
}

func TestCodexDeadlineRecoveryOnlyUsesCurrentCompletePNG(t *testing.T) {
	raw := samplePNG(t)
	for _, kind := range []string{"valid", "coarse timestamp", "preexisting", "empty", "truncated", "stale", "symlink", "other thread", "multiple", "cancel", "command failure", "delivery failure"} {
		t.Run(kind, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, "generated_images", "current")
			file := filepath.Join(dir, "ig.png")
			write := func(path string, data []byte) {
				t.Helper()
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			makeDir := func() {
				t.Helper()
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if kind == "preexisting" {
				makeDir()
				write(file, raw)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			b := BuiltinCodex{CodexHome: home}
			b.Runner = runFunc(func(c context.Context, r codex.Request) (codex.RunResult, error) {
				makeDir()
				switch kind {
				case "coarse timestamp", "stale":
					write(file, raw)
					mtime := time.Now().Add(-500 * time.Millisecond)
					if kind == "stale" {
						mtime = time.Unix(1, 0)
					}
					if err := os.Chtimes(file, mtime, mtime); err != nil {
						t.Fatal(err)
					}
				case "command failure":
					write(file, raw)
					return codex.RunResult{Stdout: `{"type":"thread.started","thread_id":"current"}`}, errors.New("exit status 1")
				case "empty", "preexisting":
				case "truncated":
					write(file, raw[:len(raw)-8])
				case "symlink":
					target := filepath.Join(home, "other.png")
					write(target, raw)
					if err := os.Symlink(target, file); err != nil {
						t.Skip("no symlink support")
					}
				case "other thread":
					write(filepath.Join(home, "generated_images", "other.png"), raw)
				case "multiple":
					write(file, raw)
					write(filepath.Join(dir, "next.png"), raw)
				case "cancel":
					write(file, raw)
					cancel()
				default:
					write(file, raw)
				}
				return codex.RunResult{Stdout: "{\"type\":\"thread.started\",\"thread_id\":\"current\"}\nSaved to: file:///unrelated.png\n"}, context.DeadlineExceeded
			})
			if kind == "delivery failure" {
				b.DeliveryDir = filepath.Join(home, "not-a-dir")
				write(b.DeliveryDir, raw)
			}
			got, err := b.Generate(ctx, GenerateRequest{})
			if kind == "valid" || kind == "coarse timestamp" {
				if err != nil || got.Path != file {
					t.Fatalf("did not recover valid file: %v", err)
				}
				return
			}
			if err == nil || Retryable(err) || got.Path != "" {
				t.Fatalf("unsafe recovery or retry: %v", err)
			}
			if kind == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal("ignored cancellation")
			}
		})
	}
}

type runFunc func(context.Context, codex.Request) (codex.RunResult, error)

func (f runFunc) Run(ctx context.Context, r codex.Request) (codex.RunResult, error) { return f(ctx, r) }

func TestRecoverPNGAtItemDeadlineUsesValidatedBytes(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "generated_images", "current")
	raw := samplePNG(t)
	path := filepath.Join(dir, "ig.png")
	b := BuiltinCodex{CodexHome: home, DeliveryDir: t.TempDir(), CleanupSourceThreadDir: true}
	b.Runner = runFunc(func(ctx context.Context, _ codex.Request) (codex.RunResult, error) {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		<-ctx.Done()
		return codex.RunResult{Stdout: "{\"type\":\"thread.started\",\"thread_id\":\"current\"}\n"}, ctx.Err()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	result, err := b.Generate(ctx, GenerateRequest{RecordPhase: func(phase string, _ time.Time, _ string) {
		if phase == "image.recovered" {
			if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(result.Path); err != nil || !bytes.Equal(got, raw) {
		t.Fatal("delivery did not use verified bytes")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "changed" {
		t.Fatal("changed file removed")
	}
}
