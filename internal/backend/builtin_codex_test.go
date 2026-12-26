package backend

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/walker1211/codex-imgen/internal/codex"
	"github.com/walker1211/codex-imgen/internal/files"
	"github.com/walker1211/codex-imgen/internal/parser"
)

func fakeImageRunner(t *testing.T, thread string, data []byte) commandRunnerFunc {
	t.Helper()
	return func(ctx context.Context, req codex.Request) (codex.RunResult, error) {
		writeSourceImage(t, req.CodexHome, thread, "ig_test.png", string(data))
		return codex.RunResult{Stdout: `{"type":"thread.started","thread_id":"` + thread + `"}`}, nil
	}
}

func TestBuiltinCodexGenerateOneImage(t *testing.T) {
	home := t.TempDir()
	data := samplePNG(t)
	b := BuiltinCodex{CodexHome: home, Runner: fakeImageRunner(t, "current", data)}
	got, err := b.Generate(t.Context(), GenerateRequest{})
	if err != nil || !matchesFile(got.Path, data) {
		t.Fatal("missing source output")
	}
}

func TestBuiltinCodexNormalExitUsesActualImageFormat(t *testing.T) {
	var jpegData bytes.Buffer
	if err := jpeg.Encode(&jpegData, image.NewRGBA(image.Rect(0, 0, 1, 2)), nil); err != nil {
		t.Fatal(err)
	}
	webpData, err := base64.StdEncoding.DecodeString("UklGRh4AAABXRUJQVlA4TBEAAAAvAQAAAAdQmkrUqv+BiOh/AAA=")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, ext string
		data      []byte
	}{
		{"image.JPEG", ".jpg", jpegData.Bytes()},
		{"image.webp", ".webp", webpData},
		{"image.png", ".jpg", jpegData.Bytes()},
		{"truncated.jpg", "", jpegData.Bytes()[:jpegData.Len()-3]},
		{"broken.webp", "", webpData[:len(webpData)-3]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := BuiltinCodex{CodexHome: t.TempDir(), DeliveryDir: t.TempDir(), CleanupSourceThreadDir: true}
			b.Runner = commandRunnerFunc(func(context.Context, codex.Request) (codex.RunResult, error) {
				writeSourceImage(t, b.CodexHome, "current", tc.name, string(tc.data))
				return codex.RunResult{Stdout: `{"type":"thread.started","thread_id":"current"}`}, nil
			})
			got, err := b.Generate(t.Context(), GenerateRequest{})
			if tc.ext == "" {
				source := filepath.Join(b.CodexHome, "generated_images", "current", tc.name)
				if err == nil || Retryable(err) || !matchesFile(source, tc.data) {
					t.Fatal("invalid image accepted, retried, or removed")
				}
				return
			}
			if err != nil || filepath.Ext(got.Path) != tc.ext || !matchesFile(got.Path, tc.data) {
				t.Fatal("incorrect format or content")
			}
		})
	}
}

func TestBuiltinCodexGenerateRejectsReplayAfterCommandExit(t *testing.T) {
	b := BuiltinCodex{Command: filepath.Join("..", "..", "testdata", "codex-exit-9.sh"), CodexHome: t.TempDir()}
	_, err := b.Generate(t.Context(), GenerateRequest{})
	if err == nil || Retryable(err) || !strings.Contains(err.Error(), "execution failed") || strings.Contains(err.Error(), "codex failed") {
		t.Fatal("expected a sanitized execution error")
	}
}

func TestBuiltinCodexGenerateNeverForwardsProcessData(t *testing.T) {
	for _, commandErr := range []error{nil, errors.New("private execution details")} {
		b := BuiltinCodex{CodexHome: t.TempDir(), Runner: commandRunnerFunc(func(context.Context, codex.Request) (codex.RunResult, error) {
			return codex.RunResult{
				Stdout: `{"type":"item.completed","item":{"type":"agent_message","text":"private stdout"}}`,
				Stderr: "private stderr",
			}, commandErr
		})}
		got, err := b.Generate(t.Context(), GenerateRequest{})
		if err == nil || Retryable(err) || strings.Contains(err.Error(), "private") || got.RawOutput != "" {
			t.Fatal("untrusted subprocess data was exposed")
		}
	}
}

func TestBuiltinCodexGenerateReportsDeadlineExceeded(t *testing.T) {
	backend := BuiltinCodex{
		Command: filepath.Join("..", "..", "testdata", "codex-thread-success.sh"),
		Timeout: time.Nanosecond,
	}

	_, err := backend.Generate(context.Background(), GenerateRequest{Prompt: "$imagegen draw a dragon"})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "deadline exceeded") {
		t.Fatalf("expected deadline exceeded in error, got %q", err.Error())
	}
}

type recordingRunner struct{ req codex.Request }

func (r *recordingRunner) Run(ctx context.Context, req codex.Request) (codex.RunResult, error) {
	r.req = req
	return codex.RunResult{Stdout: "Saved to: file:///tmp/1.png\n"}, nil
}

func TestBuiltinCodexGenerateBuildsExecArgsWithImages(t *testing.T) {
	runner := &recordingRunner{}
	backend := BuiltinCodex{Command: "codex", Runner: runner}
	inputs := []string{filepath.Join(t.TempDir(), "1.png"), filepath.Join(t.TempDir(), "2.png")}
	for _, path := range inputs {
		if err := os.WriteFile(path, samplePNG(t), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = backend.Generate(context.Background(), GenerateRequest{Prompt: "$imagegen draw a dragon", Images: inputs})
	if len(runner.req.Args) != 8 {
		t.Fatal("missing arguments")
	}
	first, second := runner.req.Args[3], runner.req.Args[5]
	if first == second || first == inputs[0] || second == inputs[1] {
		t.Fatal("expected separate private copies")
	}
	for _, p := range []string{first, second} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal("snapshot retained")
		}
	}
	want := []string{"exec", "--json", "--image", first, "--image", second, "--", "$imagegen draw a dragon"}
	if !reflect.DeepEqual(runner.req.Args, want) {
		t.Fatalf("args = %#v, want %#v", runner.req.Args, want)
	}
}

func TestBuiltinCodexGenerateBuildsExecArgsWithReasoningEffort(t *testing.T) {
	runner := &recordingRunner{}
	backend := BuiltinCodex{Command: "codex", Model: "gpt-5.6-terra", ReasoningEffort: "high", Runner: runner}
	_, _ = backend.Generate(context.Background(), GenerateRequest{Prompt: "$imagegen draw a dragon"})
	want := []string{"exec", "--json", "--config", `model_reasoning_effort="high"`, "--model", "gpt-5.6-terra", "--", "$imagegen draw a dragon"}
	if !reflect.DeepEqual(runner.req.Args, want) {
		t.Fatalf("args = %#v, want %#v", runner.req.Args, want)
	}
}

func TestBuiltinCodexGeneratePassesCodexHome(t *testing.T) {
	runner := &recordingRunner{}
	codexHome := t.TempDir()
	backend := BuiltinCodex{Command: "codex", CodexHome: codexHome, Runner: runner}
	_, _ = backend.Generate(context.Background(), GenerateRequest{Prompt: "$imagegen draw a dragon"})
	if runner.req.CodexHome != codexHome {
		t.Fatalf("CodexHome = %q, want %q", runner.req.CodexHome, codexHome)
	}
}

func TestBuiltinCodexGenerateDeliveryAndCleanup(t *testing.T) {
	data := samplePNG(t)
	for _, mode := range []string{"default", "cleanup", "no delivery", "nested delivery", "URI only", "late file", "changed source"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, "generated_images", "current")
			source := filepath.Join(dir, "ig_test.png")
			b := BuiltinCodex{
				CodexHome: home, DeliveryDir: t.TempDir(), CleanupSourceThreadDir: mode != "default",
				Runner: fakeImageRunner(t, "current", data),
			}
			switch mode {
			case "no delivery":
				b.DeliveryDir = ""
			case "nested delivery":
				b.DeliveryDir = filepath.Join(dir, "out")
			case "URI only":
				b.Runner = commandRunnerFunc(func(context.Context, codex.Request) (codex.RunResult, error) {
					writeSourceImage(t, home, "current", "ig_test.png", string(data))
					return codex.RunResult{Stdout: "Saved to: " + parser.FileURI(source) + "\n", Stderr: "private"}, nil
				})
			}
			got, err := b.Generate(t.Context(), GenerateRequest{RecordPhase: func(phase string, _ time.Time, _ string) {
				if phase != "parser.completed" {
					return
				}
				switch mode {
				case "late file":
					writeSourceImage(t, home, "current", "second.png", string(data))
				case "changed source":
					info, err := os.Stat(source)
					if err != nil {
						t.Fatal(err)
					}
					writeSourceImage(t, home, "current", "ig_test.png", strings.Repeat("x", len(data)))
					if err := os.Chtimes(source, info.ModTime(), info.ModTime()); err != nil {
						t.Fatal(err)
					}
				}
			}})
			if err != nil || got.RawOutput != "" || !matchesFile(got.Path, data) || got.URI != parser.FileURI(got.Path) {
				t.Fatalf("invalid delivery: %v", err)
			}
			if mode == "no delivery" {
				if got.Path != source {
					t.Fatal("expected source image")
				}
			} else {
				dir, err := filepath.EvalSymlinks(b.DeliveryDir)
				_, _, managed := files.ParseCodexDelivery(filepath.Base(got.Path))
				if err != nil || filepath.Dir(got.Path) != dir || !managed {
					t.Fatal("unexpected delivery path")
				}
			}
			if _, err := os.Stat(filepath.Dir(dir)); err != nil {
				t.Fatal("generated_images removed")
			}
			if mode == "cleanup" {
				if _, err := os.Stat(dir); !os.IsNotExist(err) {
					t.Fatal("verified source not cleaned up")
				}
			} else if _, err := os.Stat(source); err != nil {
				t.Fatal("unverified or undelivered source removed")
			}
			if mode == "late file" && !matchesFile(filepath.Join(dir, "second.png"), data) {
				t.Fatal("late file removed")
			}
		})
	}
}

func TestBuiltinCodexRejectsUnsafeSavedTo(t *testing.T) {
	home := t.TempDir()
	raw := samplePNG(t)
	external := filepath.Join(t.TempDir(), "ig_external.png")
	root := filepath.Join(home, "generated_images", "ig_root.png")
	nested := writeSourceImage(t, home, filepath.Join("thread", "nested"), "ig_nested.png", string(raw))
	old := writeSourceImage(t, home, "old", "ig.png", string(raw))
	for _, path := range []string{external, root, nested, old} {
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		b := BuiltinCodex{CodexHome: home, DeliveryDir: t.TempDir(), CleanupSourceThreadDir: true,
			Runner: commandRunnerFunc(func(context.Context, codex.Request) (codex.RunResult, error) {
				return codex.RunResult{Stdout: "Saved to: " + parser.FileURI(path)}, nil
			})}
		if _, err := b.Generate(t.Context(), GenerateRequest{}); err == nil || Retryable(err) || !matchesFile(path, raw) {
			t.Fatal("unsafe source accepted, replayable or removed")
		}
	}
}

func TestBuiltinCodexProtectsCurrentAndConcurrentBatches(t *testing.T) {
	dir := t.TempDir()
	raw := samplePNG(t)
	notes := writeDeliveryFile(t, dir, "notes.txt", "user data", time.Unix(1, 0))
	photo := writeDeliveryFile(t, dir, "photo.png", string(raw), time.Unix(1, 0))
	generate := func(ctx context.Context, maxFiles int) string {
		t.Helper()
		b := BuiltinCodex{CodexHome: t.TempDir(), DeliveryDir: dir, DeliveryMaxFiles: maxFiles,
			CleanupSourceThreadDir: true, Runner: fakeImageRunner(t, "same-name", raw)}
		got, err := b.Generate(ctx, GenerateRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return got.Path
	}
	old := generate(t.Context(), 0)
	batch, finish := WithDeliveryBatch(t.Context())
	defer finish()
	first := generate(batch, 1)
	second := generate(batch, 1)
	if first == second {
		t.Fatal("same basename overwritten")
	}
	third := generate(t.Context(), 1)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old owned file was not pruned")
	}
	for _, path := range []string{first, second, third, photo} {
		if !matchesFile(path, raw) {
			t.Fatal("active or unrelated image lost")
		}
	}
	finish()
	newest := generate(t.Context(), 1)
	if !matchesFile(notes, []byte("user data")) || !matchesFile(newest, raw) || !matchesFile(photo, raw) {
		t.Fatal("unrelated files or newest image lost")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 3 {
		t.Fatal("old files or temporary markers remain")
	}
}

func TestConcurrentDeliveryBatches(t *testing.T) {
	dir := t.TempDir()
	raw := samplePNG(t)
	image := verifiedImage{data: raw, ext: ".png"}
	var wg sync.WaitGroup
	paths := make(chan string, 12)
	for range 3 {
		batch := newDeliveryBatch()
		defer batch.finish()
		for range 4 {
			wg.Go(func() {
				path, err := batch.writeDeliveryImage(dir, 1, image)
				if err != nil {
					t.Error(err)
					return
				}
				paths <- path
			})
		}
	}
	wg.Wait()
	close(paths)
	seen := map[string]bool{}
	for path := range paths {
		if seen[path] || !matchesFile(path, raw) {
			t.Fatal("concurrent delivery lost or overwritten")
		}
		seen[path] = true
	}
}

func writeSourceImage(t *testing.T, codexHome string, threadID string, name string, content string) string {
	t.Helper()
	path := filepath.Join(codexHome, "generated_images", threadID, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll source failed: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile source failed: %v", err)
	}
	return path
}

func writeDeliveryFile(t *testing.T, dir string, name string, content string, modTime time.Time) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile delivery file failed: %v", err)
	}
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatalf("Chtimes delivery file failed: %v", err)
	}
	return path
}

func TestBuiltinCodexGenerateRecordsParserPhases(t *testing.T) {
	var phases []string
	backend := BuiltinCodex{CodexHome: t.TempDir(), Runner: fakeImageRunner(t, "current", samplePNG(t))}

	_, err := backend.Generate(context.Background(), GenerateRequest{
		Prompt: "$imagegen draw a dragon",
		RecordPhase: func(phase string, occurredAt time.Time, detail string) {
			phases = append(phases, phase)
		},
	})
	if err != nil {
		t.Fatalf("Generate returned error: %v", err)
	}

	want := []string{"parser.started", "parser.completed"}
	if !reflect.DeepEqual(phases, want) {
		t.Fatalf("phases = %#v, want %#v", phases, want)
	}
}

func TestBuiltinCodexGenerateRecordsParserFailed(t *testing.T) {
	var phases []string
	backend := BuiltinCodex{Command: "codex", Runner: commandRunnerFunc(func(ctx context.Context, req codex.Request) (codex.RunResult, error) {
		return codex.RunResult{Stdout: "no image path\n"}, nil
	})}

	_, err := backend.Generate(context.Background(), GenerateRequest{
		Prompt: "$imagegen draw a dragon",
		RecordPhase: func(phase string, occurredAt time.Time, detail string) {
			phases = append(phases, phase)
		},
	})
	if err == nil {
		t.Fatal("expected parser error")
	}

	want := []string{"parser.started", "parser.failed"}
	if !reflect.DeepEqual(phases, want) {
		t.Fatalf("phases = %#v, want %#v", phases, want)
	}
}

type commandRunnerFunc func(context.Context, codex.Request) (codex.RunResult, error)

func (f commandRunnerFunc) Run(ctx context.Context, req codex.Request) (codex.RunResult, error) {
	return f(ctx, req)
}

func TestBuiltinCodexBatchKeepsPreviousDeliveryAsInput(t *testing.T) {
	raw := samplePNG(t)
	for _, mode := range []string{"direct", "relative", "symlink", "hardlink"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			b := BuiltinCodex{CodexHome: t.TempDir(), DeliveryDir: dir, DeliveryMaxFiles: 1}
			b.Runner = fakeImageRunner(t, "original", raw)
			original, err := b.Generate(t.Context(), GenerateRequest{})
			if err != nil {
				t.Fatal(err)
			}
			input := original.Path
			switch mode {
			case "relative":
				b.CWD = filepath.Dir(dir)
				input = filepath.Join(filepath.Base(dir), filepath.Base(input))
			case "symlink", "hardlink":
				input = filepath.Join(t.TempDir(), "alias.png")
				link := os.Symlink
				if mode == "hardlink" {
					link = os.Link
				}
				if err := link(original.Path, input); err != nil {
					t.Skip("link unavailable")
				}
			}
			ctx, finish := WithDeliveryBatch(t.Context())
			defer finish()
			request := GenerateRequest{Images: []string{input}}
			for _, thread := range []string{"first", "second"} {
				b.Runner = commandRunnerFunc(func(ctx context.Context, r codex.Request) (codex.RunResult, error) {
					if !matchesFile(original.Path, raw) {
						t.Fatal("input removed before generation")
					}
					return fakeImageRunner(t, thread, raw).Run(ctx, r)
				})
				if _, err := b.Generate(ctx, request); err != nil {
					t.Fatal(err)
				}
				if !matchesFile(original.Path, raw) {
					t.Fatal("input pruned during batch")
				}
			}
			// A separate batch must not remove the first consumer's protection.
			b.Runner = fakeImageRunner(t, "other-consumer", raw)
			if _, err := b.Generate(t.Context(), request); err != nil {
				t.Fatal(err)
			}
			b.Runner = fakeImageRunner(t, "unrelated", raw)
			if _, err := b.Generate(t.Context(), GenerateRequest{}); err != nil {
				t.Fatal(err)
			}
			if !matchesFile(original.Path, raw) {
				t.Fatal("active input pruned by concurrent batch")
			}
			finish()
			b.Runner = fakeImageRunner(t, "after-release", raw)
			if _, err := b.Generate(t.Context(), GenerateRequest{}); err != nil {
				t.Fatal(err)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
				t.Fatal("released input or temporary files remain")
			}
		})
	}
}

func TestConcurrentReferenceUsersReleaseIndependently(t *testing.T) {
	dir := t.TempDir()
	raw := samplePNG(t)
	image := verifiedImage{data: raw, ext: ".png"}
	producer := newDeliveryBatch()
	input, err := producer.writeDeliveryImage(dir, 0, image)
	if err != nil {
		t.Fatal(err)
	}
	producer.finish()
	first, second := newDeliveryBatch(), newDeliveryBatch()
	defer first.finish()
	defer second.finish()
	var wg sync.WaitGroup
	for _, reader := range []*deliveryBatch{first, second, first, second} {
		wg.Go(func() {
			if err := reader.protectReferences(t.Context(), "", []string{input}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatal("reference registration modified the input directory")
	}
	first.finish()
	if _, err := producer.writeDeliveryImage(dir, 1, image); err != nil {
		t.Fatal(err)
	}
	defer producer.finish()
	if !matchesFile(input, raw) {
		t.Fatal("second reader lost its reference")
	}
	second.finish()
	if err := pruneDeliveryDir(dir, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(input); !os.IsNotExist(err) {
		t.Fatal("released reference still protected")
	}
}

func TestRetentionPreservesModifiedDelivery(t *testing.T) {
	raw := samplePNG(t)
	for _, mode := range []string{"replace", "edit"} {
		t.Run(mode, func(t *testing.T) {
			b := BuiltinCodex{CodexHome: t.TempDir(), Runner: fakeImageRunner(t, "first", raw), DeliveryDir: t.TempDir(), DeliveryMaxFiles: 1}
			got, err := b.Generate(t.Context(), GenerateRequest{})
			if err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(got.Path)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "replace" {
				if err := os.Rename(got.Path, got.Path+".saved"); err != nil {
					t.Fatal(err)
				}
			}
			changed := bytes.Repeat([]byte("x"), len(raw))
			if err := os.WriteFile(got.Path, changed, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(got.Path, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			b.Runner = fakeImageRunner(t, "second", raw)
			if _, err := b.Generate(t.Context(), GenerateRequest{}); err != nil {
				t.Fatal(err)
			}
			if !matchesFile(got.Path, changed) {
				t.Fatal("user-edited file pruned by name")
			}
		})
	}
}

func TestMissingReferenceDoesNotStartCodex(t *testing.T) {
	runner := &recordingRunner{}
	b := BuiltinCodex{Runner: runner, CodexHome: t.TempDir()}
	_, err := b.Generate(t.Context(), GenerateRequest{Images: []string{filepath.Join(t.TempDir(), "missing.png")}})
	if !errors.Is(err, ErrNoRetry) || len(runner.req.Args) != 0 {
		t.Fatal("dispatched without reference")
	}
}
