package backend

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/walker1211/codex-imgen/internal/codex"
)

func TestDeliveryAliasSwitchKeepsWholeBatch(t *testing.T) {
	a, b, d := t.TempDir(), t.TempDir(), t.TempDir()
	out := filepath.Join(d, "out")
	if err := os.Symlink(a, out); err != nil {
		t.Skip("symlinks unavailable")
	}
	raw := samplePNG(t)
	gen := BuiltinCodex{CodexHome: t.TempDir(), DeliveryDir: out, DeliveryMaxFiles: 1, CleanupSourceThreadDir: true}
	ctx, release := WithDeliveryBatch(t.Context())
	defer release()
	var paths []string
	for i, name := range []string{"one", "two", "three"} {
		if i == 1 {
			if err := os.Symlink(b, filepath.Join(d, "new")); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(filepath.Join(d, "new"), out); err != nil {
				t.Fatal(err)
			}
		}
		gen.Runner = fakeImageRunner(t, name, raw)
		got, err := gen.Generate(ctx, GenerateRequest{})
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, got.Path)
	}
	release()
	for _, path := range paths {
		if !matchesFile(path, raw) {
			t.Fatal("alias redirected or pruned current delivery")
		}
	}
	if es, err := os.ReadDir(a); err != nil || len(es) != 3 {
		t.Fatal("incorrect target or marker leak")
	}
	if es, err := os.ReadDir(b); err != nil || len(es) != 0 {
		t.Fatal("modified substitute directory")
	}
}

func TestChangedBatchMarkerStopsCleanup(t *testing.T) {
	raw := samplePNG(t)
	b := BuiltinCodex{CodexHome: t.TempDir(), DeliveryDir: t.TempDir(), Runner: fakeImageRunner(t, "one", raw), CleanupSourceThreadDir: true, DeliveryMaxFiles: 1}
	ctx, release := WithDeliveryBatch(t.Context())
	defer release()
	one, err := b.Generate(ctx, GenerateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	markers, err := filepath.Glob(filepath.Join(b.DeliveryDir, "*.active"))
	if err != nil || len(markers) != 1 {
		t.Fatal("no marker")
	}
	if err := os.Rename(markers[0], markers[0]+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(markers[0], []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	b.Runner = fakeImageRunner(t, "two", raw)
	if _, err := b.Generate(ctx, GenerateRequest{}); !errors.Is(err, ErrNoRetry) {
		t.Fatal("unprotected delivery accepted")
	}
	release()
	if _, err := os.Stat(markers[0]); err != nil || !matchesFile(one.Path, raw) || !matchesFile(filepath.Join(b.CodexHome, "generated_images", "two", "ig_test.png"), raw) {
		t.Fatal("deleted unrelated marker or source")
	}
}

func TestCodexUsesPrivateReferenceAcrossConcurrentSourceEdit(t *testing.T) {
	data := samplePNG(t)
	source := filepath.Join(t.TempDir(), "ref.png")
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, release := WithDeliveryBatch(t.Context())
	defer release()
	b := BuiltinCodex{CodexHome: t.TempDir()}
	var frozen string
	for _, thread := range []string{"a", "b"} {
		b.Runner = commandRunnerFunc(func(ctx context.Context, req codex.Request) (codex.RunResult, error) {
			path := req.Args[3]
			if frozen == "" {
				frozen = path
				if err := os.WriteFile(source, []byte("new content"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if path == source || path != frozen || !matchesFile(path, data) {
				t.Fatal("child read a different reference")
			}
			return fakeImageRunner(t, thread, data).Run(ctx, req)
		})
		if _, err := b.Generate(ctx, GenerateRequest{Images: []string{source}}); err != nil {
			t.Fatal(err)
		}
	}
	release()
	if _, err := os.Stat(frozen); !os.IsNotExist(err) {
		t.Fatal("private copy left behind")
	}
	if !matchesFile(source, []byte("new content")) {
		t.Fatal("source edit lost")
	}
}

func TestRelativeDeliveryDoesNotFollowSwitchedPWD(t *testing.T) {
	a, b, base := t.TempDir(), t.TempDir(), t.TempDir()
	alias := filepath.Join(base, "cwd")
	if os.Symlink(a, alias) != nil {
		t.Skip("symlinks unavailable")
	}
	t.Chdir(alias)
	t.Setenv("PWD", alias)
	raw := samplePNG(t)
	gen := BuiltinCodex{CodexHome: t.TempDir(), DeliveryDir: "out", CleanupSourceThreadDir: true, DeliveryMaxFiles: 1}
	ctx, release := WithDeliveryBatch(t.Context())
	defer release()
	gen.Runner = fakeImageRunner(t, "one", raw)
	one, err := gen.Generate(ctx, GenerateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(b, alias); err != nil {
		t.Fatal(err)
	}
	gen.Runner = fakeImageRunner(t, "two", raw)
	two, err := gen.Generate(ctx, GenerateRequest{})
	if err != nil || !matchesFile(one.Path, raw) || !matchesFile(two.Path, raw) {
		t.Fatal("relative delivery changed with PWD")
	}
}

func TestCodexRelativeReferenceCannotSwitchDirectory(t *testing.T) {
	for _, firstInShell := range []bool{true, false} {
		t.Chdir(t.TempDir())
		cwd := t.TempDir()
		raw := samplePNG(t)
		const input = "ref.png"
		other := []byte("different input")
		fallback := raw
		if firstInShell {
			if err := os.WriteFile(input, raw, 0600); err != nil {
				t.Fatal(err)
			}
			fallback = other
		}
		if err := os.WriteFile(filepath.Join(cwd, input), fallback, 0600); err != nil {
			t.Fatal(err)
		}
		ctx, release := WithDeliveryBatch(t.Context())
		defer release()
		gen := BuiltinCodex{CWD: cwd, CodexHome: t.TempDir()}
		calls := 0
		for i, thread := range []string{"one", "two"} {
			gen.Runner = commandRunnerFunc(func(ctx context.Context, req codex.Request) (codex.RunResult, error) {
				calls++
				if !matchesFile(req.Args[len(req.Args)-3], raw) {
					t.Fatal("switched to namesake reference")
				}
				return fakeImageRunner(t, thread, raw).Run(ctx, req)
			})
			_, err := gen.Generate(ctx, GenerateRequest{Images: []string{input}})
			if i == 1 && firstInShell {
				if !errors.Is(err, ErrNoRetry) || calls != 1 {
					t.Fatal("missing original must stop before generation")
				}
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				if firstInShell {
					err = os.Remove(input)
				} else {
					err = os.WriteFile(input, other, 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		release()
	}
}

func TestCodexSnapshotLimitsAndCancellation(t *testing.T) {
	input := filepath.Join(t.TempDir(), "ref.png")
	if err := os.WriteFile(input, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(input, maxImageBytes+1); err != nil {
		t.Fatal(err)
	}
	gen := BuiltinCodex{CodexHome: t.TempDir(), Runner: commandRunnerFunc(func(context.Context, codex.Request) (codex.RunResult, error) {
		t.Fatal("launched on oversized reference")
		return codex.RunResult{}, nil
	})}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	if _, err := gen.Generate(t.Context(), GenerateRequest{Images: []string{input}}); !errors.Is(err, ErrNoRetry) {
		t.Fatal("oversized input accepted")
	}
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Fatal("private snapshot leaked")
	}
	ctx, cancel := context.WithCancel(t.Context())
	r := snapshotReader{ctx, bytes.NewReader([]byte("abc"))}
	if _, err := r.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	cancel()
	if n, err := r.Read(make([]byte, 1)); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatal("continued copying after cancellation")
	}
}

func TestReferenceCapacityAcrossBatches(t *testing.T) {
	file := filepath.Join(t.TempDir(), "ref.png")
	if err := os.WriteFile(file, samplePNG(t), 0600); err != nil {
		t.Fatal(err)
	}
	hold := func() (func(), error) {
		ctx, release := WithDeliveryBatch(t.Context())
		t.Cleanup(release)
		return release, ProtectBatchInputs(ctx, BuiltinCodex{}, []string{file, file})
	}
	var release func()
	for range cap(referenceSlots) {
		var err error
		if release, err = hold(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := hold(); !errors.Is(err, ErrReferenceCapacity) {
		t.Fatal("active batches exceeded the descriptor budget")
	}
	release()
	if _, err := hold(); err != nil {
		t.Fatal("did not release descriptor budget")
	}
}

func TestCodexPreservesEditedPrivateSnapshot(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
	input := filepath.Join(dir, "input.png")
	if err := os.WriteFile(input, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	batch := newDeliveryBatch()
	defer batch.finish()
	if err := batch.pin(t.Context(), input, nil); err != nil {
		t.Fatal(err)
	}
	path, err := batch.reference(input).codexInput(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := batch.reference(input).codexInput(t.Context()); err == nil {
		t.Fatal("reused an edited snapshot for another generation")
	}
	batch.finish()
	if b, err := os.ReadFile(path); err != nil || string(b) != "modified" {
		t.Fatal("removed an edited snapshot")
	}
	if b, err := os.ReadFile(input); err != nil || string(b) != "original" {
		t.Fatal("modified the input")
	}
}
