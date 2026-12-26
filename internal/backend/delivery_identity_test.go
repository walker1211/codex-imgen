package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/walker1211/codex-imgen/internal/codex"
	"github.com/walker1211/codex-imgen/internal/config"
)

func TestImagesAPIReadsPinnedReference(t *testing.T) {
	raw := samplePNG(t)
	var other bytes.Buffer
	if err := png.Encode(&other, image.NewGray(image.Rect(0, 0, 3, 1))); err != nil {
		t.Fatal(err)
	}
	a, b := t.TempDir(), t.TempDir()
	g := BuiltinCodex{CodexHome: t.TempDir(), DeliveryDir: a, DeliveryMaxFiles: 1, Runner: fakeImageRunner(t, "first", raw)}
	old, err := g.Generate(t.Context(), GenerateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(b, filepath.Base(old.Path))
	if err := os.WriteFile(target, other.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(b, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(b, "sub"), filepath.Join(a, "link")); err != nil {
		t.Skip("symlinks unavailable")
	}
	input := a + "/link/../" + filepath.Base(old.Path)
	if !matchesFile(input, other.Bytes()) {
		t.Skip("platform normalizes parent before resolving symlink")
	}
	ch := make(chan []byte, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, _, err := r.FormFile("image")
		if err != nil {
			t.Error("no upload")
			return
		}
		defer f.Close()
		data, err := io.ReadAll(f)
		if err != nil {
			t.Error("bad upload")
			return
		}
		ch <- data
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": raw}}})
	}))
	defer srv.Close()
	api, err := NewImagesAPI(srv.URL, "fixture", config.ImageOptions{Model: "fixture"}, t.TempDir(), "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx, release := WithDeliveryBatch(t.Context())
	defer release()
	req := GenerateRequest{Images: []string{input}, Prompt: "edit"}
	if err := ProtectBatchInputs(ctx, api, req.Images); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if _, err := api.Generate(ctx, req); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(<-ch, other.Bytes()) {
			t.Fatal("uploaded an unpinned image")
		}
		if i == 0 {
			g.Runner = fakeImageRunner(t, "next", raw)
			if _, err := g.Generate(t.Context(), GenerateRequest{}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(old.Path); !os.IsNotExist(err) {
				t.Fatal("unrelated file was pinned")
			}
		}
	}
	if err := os.WriteFile(filepath.Join(b, "new.png"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(b, "new.png"), target); err != nil {
		t.Fatal(err)
	}
	if _, err := api.Generate(ctx, req); !errors.Is(err, ErrImagesAPI) || len(ch) != 0 {
		t.Fatal("replaced input submitted")
	}
}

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

func TestImagesAPISameSizeRewriteCannotChangeBatch(t *testing.T) {
	ref := filepath.Join(t.TempDir(), "ref.png")
	raw := samplePNG(t)
	if err := os.WriteFile(ref, raw, 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(ref)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": raw}}})
	}))
	defer srv.Close()
	g, err := NewImagesAPI(srv.URL, "test", config.ImageOptions{Model: "test"}, t.TempDir(), "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx, release := WithDeliveryBatch(t.Context())
	defer release()
	req := GenerateRequest{Images: []string{ref}, Prompt: "fixture"}
	if _, err := g.Generate(ctx, req); err != nil {
		t.Fatal(err)
	}
	newRaw := bytes.Clone(raw)
	newRaw[len(newRaw)-1] ^= 1
	if err := os.WriteFile(ref, newRaw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(ref, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Generate(ctx, req); !errors.Is(err, ErrImagesAPI) || calls.Load() != 1 {
		t.Fatal("same-length replacement was transmitted")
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

func TestAPIResolvesDeliveryBeforeSending(t *testing.T) {
	a, b, root := t.TempDir(), t.TempDir(), t.TempDir()
	alias := filepath.Join(root, "out")
	if os.Symlink(a, alias) != nil {
		t.Skip("symlinks unavailable")
	}
	raw := samplePNG(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			if os.Remove(alias) != nil || os.Symlink(b, alias) != nil {
				t.Error("could not switch symlink")
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": raw}}})
	}))
	defer srv.Close()
	g, err := NewImagesAPI(srv.URL, "test", config.ImageOptions{Model: "test"}, alias, "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx, release := WithDeliveryBatch(t.Context())
	defer release()
	for range 2 {
		got, err := g.Generate(ctx, GenerateRequest{Prompt: "fixture"})
		if err != nil || !matchesFile(got.Path, raw) {
			t.Fatal("lost paid output")
		}
	}
	if entries, err := os.ReadDir(a); err != nil || len(entries) != 2 || calls.Load() != 2 {
		t.Fatal("changed delivery location")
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

func TestDeliveryResolvesLinksBeforeParent(t *testing.T) {
	base, real := t.TempDir(), t.TempDir()
	for _, p := range []string{filepath.Join(real, "sub"), filepath.Join(real, "out"), filepath.Join(base, "out")} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(base, "link")
	if os.Symlink(filepath.Join(real, "sub"), alias) != nil {
		t.Skip("symlinks unavailable")
	}
	t.Chdir(alias)
	t.Setenv("PWD", alias)
	expected, err := filepath.EvalSymlinks(filepath.Join(real, "out"))
	if err != nil {
		t.Fatal(err)
	}
	raw := samplePNG(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": raw}}})
	}))
	defer srv.Close()
	t.Setenv("HOME", base)
	t.Setenv("USERPROFILE", base)
	cfgFile := filepath.Join(base, "test.yaml")
	if err := os.WriteFile(cfgFile, []byte("backend:\n  delivery_dir: ~/link/../out\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("IMGEN_DELIVERY_DIR", "")
	cfg, err := config.Load(cfgFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("IMGEN_DELIVERY_DIR", "~/link/../out")
	fromEnv, err := config.Load(filepath.Join(base, "missing.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{"../out", alias + "/../out", cfg.Backend.DeliveryDir, fromEnv.Backend.DeliveryDir} {
		g, err := NewImagesAPI(srv.URL, "test", config.ImageOptions{Model: "test"}, out, "", time.Second)
		if err != nil {
			t.Fatal(err)
		}
		for _, gen := range []Generator{g, BuiltinCodex{CodexHome: t.TempDir(), DeliveryDir: out, DeliveryMaxFiles: 1, Runner: fakeImageRunner(t, "one", raw)}} {
			got, err := gen.Generate(t.Context(), GenerateRequest{Prompt: "fixture"})
			if err != nil || filepath.Dir(got.Path) != expected || !matchesFile(got.Path, raw) {
				t.Fatal("wrong output directory")
			}
		}
	}
	if files, err := os.ReadDir(filepath.Join(base, "out")); err != nil || len(files) != 0 {
		t.Fatal("unrelated directory changed")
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

func TestQueuedReferenceRewriteBeforeFirstRead(t *testing.T) {
	gray := func(value byte) []byte {
		img := image.NewGray(image.Rect(0, 0, 1, 1))
		img.Pix[0] = value
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	first, other := gray(33), gray(44)
	if len(first) != len(other) || bytes.Equal(first, other) {
		t.Fatal("expected different images with the same size")
	}
	for _, mode := range []string{"api", "codex"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "ref.png")
			if err := os.WriteFile(path, first, 0600); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			var gen Generator
			if mode == "api" {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": first}}})
				}))
				defer srv.Close()
				gen, err = NewImagesAPI(srv.URL, "test", config.ImageOptions{Model: "test"}, t.TempDir(), dir, time.Second)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				gen = BuiltinCodex{CodexHome: t.TempDir(), Runner: commandRunnerFunc(func(context.Context, codex.Request) (codex.RunResult, error) {
					calls.Add(1)
					return codex.RunResult{}, errors.New("unexpected launch")
				})}
			}
			gen = NewQueuedGenerator(gen, 1)
			ctx, release := WithDeliveryBatch(t.Context())
			defer release()
			req := GenerateRequest{Images: []string{path}, Prompt: "fixture"}
			if err := ProtectBatchInputs(ctx, gen, req.Images); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, other, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
				t.Fatal(err)
			}
			after, err := os.Stat(path)
			if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
				t.Fatal("test requires unchanged identity and modification time")
			}
			got, err := gen.Generate(ctx, req)
			if err == nil || Retryable(err) || calls.Load() != 0 || got != (GenerateResult{}) || !matchesFile(path, other) {
				t.Fatal("rewritten reference was sent, retryable or modified")
			}
		})
	}
}
