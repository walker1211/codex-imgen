package backend

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/walker1211/codex-imgen/internal/codex"
	"github.com/walker1211/codex-imgen/internal/config"
)

func TestImagesAPIProtectsReplacedReservation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows disallows moving an open reservation")
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewGray(image.Rect(0, 0, 2, 1)), nil); err != nil {
		t.Fatal(err)
	}
	webp, err := base64.StdEncoding.DecodeString("UklGRh4AAABXRUJQVlA4TBEAAAAvAQAAAAdQmkrUqv+BiOh/AAA=")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, ext string
		raw       []byte
	}{
		{"remove", ".jpg", jpg.Bytes()},
		{"move", ".webp", webp},
		{"edit", ".png", samplePNG(t)},
		{"failed", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			moved := filepath.Join(dir, "moved")
			notes := []byte("unrelated content")
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				parts, err := filepath.Glob(filepath.Join(dir, ".imgen-*.part"))
				if err != nil || len(parts) != 1 {
					t.Error("output not reserved before send")
					return
				}
				switch tc.name {
				case "remove", "failed":
					err = os.Remove(parts[0])
				case "move":
					err = os.Rename(parts[0], moved)
				}
				if err != nil || os.WriteFile(parts[0], notes, 0600) != nil {
					t.Error("replacement failed")
					return
				}
				if tc.raw == nil {
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				if err := json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": tc.raw}}}); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			g, err := NewImagesAPI(server.URL, "test", config.ImageOptions{Model: "test"}, dir, "", time.Second)
			if err != nil {
				t.Fatal(err)
			}
			got, err := g.Generate(t.Context(), GenerateRequest{Prompt: "test"})
			if calls.Load() != 1 {
				t.Fatal("billable request replayed")
			}
			if tc.raw == nil {
				if !errors.Is(err, ErrImagesAPI) || Retryable(err) || got.Path != "" {
					t.Error("incorrect failed response")
				}
			} else if err != nil || filepath.Ext(got.Path) != tc.ext || !matchesFile(got.Path, tc.raw) {
				t.Error("did not deliver the verified response")
			}
			parts, err := filepath.Glob(filepath.Join(dir, ".imgen-*.part"))
			if err != nil || len(parts) != 1 || !matchesFile(parts[0], notes) {
				t.Error("replaced file modified, published or deleted")
			}
			if tc.name == "move" && !matchesFile(moved, nil) {
				t.Error("wrote through a moved reservation")
			}
		})
	}
}

func TestCodexRejectsReplacedGenerationRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows may disallow moving an open root")
	}
	for _, mode := range []string{"normal", "timeout", "early", "first-run"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			root := filepath.Join(home, "generated_images")
			other := filepath.Join(home, "other")
			name := filepath.Join("current", "ig.png")
			raw := samplePNG(t)
			if mode != "first-run" {
				if err := os.Mkdir(root, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(filepath.Join(other, "current"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(other, name), raw, 0600); err != nil {
				t.Fatal(err)
			}
			gen := BuiltinCodex{CodexHome: home, DeliveryDir: t.TempDir(), CleanupSourceThreadDir: true}
			gen.Runner = runFunc(func(_ context.Context, req codex.Request) (codex.RunResult, error) {
				if err := os.Rename(root, root+".old"); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				if err := os.Rename(other, root); err != nil {
					t.Fatal(err)
				}
				var err error
				if mode == "timeout" {
					err = context.DeadlineExceeded
				}
				if mode == "early" {
					// The early detector requires a quiet period. Never accept a swapped
					// root, even when its file looks fresh and has settled.
					time.Sleep(3100 * time.Millisecond)
					if req.CheckImage("current") {
						t.Error("early detector accepted another directory")
					}
				}
				return codex.RunResult{Stdout: `{"type":"thread.started","thread_id":"current"}`}, err
			})
			got, err := gen.Generate(t.Context(), GenerateRequest{Prompt: "test"})
			if err == nil || Retryable(err) || got.Path != "" || !matchesFile(filepath.Join(root, name), raw) {
				t.Fatal("prior image adopted or removed")
			}
			if entries, err := os.ReadDir(gen.DeliveryDir); err != nil || len(entries) != 0 {
				t.Fatal("prior image delivered")
			}
		})
	}
}

func TestCodexCleanupVerifiesThreadIdentity(t *testing.T) {
	home := t.TempDir()
	thread := filepath.Join(home, "generated_images", "current")
	origin := filepath.Join(thread, "ig_test.png")
	raw := samplePNG(t)
	gen := BuiltinCodex{CodexHome: home, DeliveryDir: t.TempDir(), CleanupSourceThreadDir: true, Runner: fakeImageRunner(t, "current", raw)}
	got, err := gen.Generate(t.Context(), GenerateRequest{RecordPhase: func(phase string, _ time.Time, _ string) {
		if phase != "parser.completed" {
			return
		}
		if err := os.Rename(thread, thread+".old"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(thread, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(filepath.Join(thread+".old", "ig_test.png"), origin); err != nil {
			t.Skip("hard links unavailable")
		}
	}})
	if err != nil || !matchesFile(got.Path, raw) || !matchesFile(origin, raw) {
		t.Fatal("removed a file in a different thread directory")
	}
}

func TestOutputPublicationNeverReplacesExistingFile(t *testing.T) {
	dir := t.TempDir()
	batch := newDeliveryBatch()
	defer batch.finish()
	target, err := batch.protect(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	out, err := target.reserveOutput()
	if err != nil {
		t.Fatal(err)
	}
	defer out.release()
	notes := []byte("keep")
	name := "previous.png"
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, notes, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := out.publish(name, samplePNG(t)); err == nil || !matchesFile(path, notes) {
		t.Fatal("published over an existing file")
	}
	if _, err := out.copyExclusive(name); err == nil || !matchesFile(path, notes) {
		t.Fatal("fallback replaced an existing file")
	}
	if _, err := out.copyExclusive("fresh.png"); err != nil || !matchesFile(filepath.Join(dir, "fresh.png"), out.data) {
		t.Fatal("exclusive copy did not preserve data")
	}
}

// Swap between reservations, when Windows also permits renaming the directory.
// Even a hard link to the genuine marker must not authorize the new directory.
func TestOutputDirectoryReplacedBetweenDeliveries(t *testing.T) {
	base := t.TempDir()
	dir, prior := filepath.Join(base, "out"), filepath.Join(base, "prior")
	batch := newDeliveryBatch()
	defer batch.finish()
	img := verifiedImage{data: samplePNG(t), ext: ".png"}
	first, err := batch.writeDeliveryImage(dir, 1, img)
	if err != nil {
		t.Fatal(err)
	}
	target, err := batch.protect(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, prior); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	marker := batchMarker(dir, target.prefix)
	if err := os.Link(batchMarker(prior, target.prefix), marker); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(notes, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := target.reserveOutput(); err == nil {
		out.release()
		t.Fatal("stale target reserved a file in the replacement directory")
	}
	if path, err := batch.writeDeliveryImage(dir, 1, img); err == nil || path != "" {
		t.Fatal("redirected the batch to the replacement directory")
	}
	batch.finish()
	if !matchesFile(filepath.Join(prior, filepath.Base(first)), img.data) || !matchesFile(notes, []byte("keep")) {
		t.Fatal("lost the original delivery or unrelated file")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Fatal("changed the replacement directory")
	}
	if current, err := os.Lstat(marker); err != nil || !os.SameFile(current, target.marker) {
		t.Fatal("removed or replaced another directory's marker")
	}
}

func TestOutputDirectorySwapKeepsVerifiedCopy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("moving open directory")
	}
	base := t.TempDir()
	dir, prior := filepath.Join(base, "out"), filepath.Join(base, "prior")
	batch := newDeliveryBatch()
	defer batch.finish()
	target, err := batch.protect(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	out, err := target.reserveOutput()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, prior); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	notes := []byte("do not touch")
	replacement := filepath.Join(dir, out.initial.Name())
	if err := os.WriteFile(replacement, notes, 0600); err != nil {
		t.Fatal(err)
	}
	raw := samplePNG(t)
	path, err := out.publish("image.png", raw)
	out.release()
	if err == nil || path != "" || !matchesFile(replacement, notes) {
		t.Fatal("used another output directory")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatal("published in another directory")
	}
	if !matchesFile(filepath.Join(prior, out.initial.Name()), raw) {
		t.Fatal("verified response not preserved for recovery")
	}
}

func TestCodexLateCleanupUsesPinnedDirectories(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("moving an open directory")
	}
	for _, mode := range []string{"root", "thread", "empty-thread"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			window := beginRecovery(home)
			if window.handle == nil {
				t.Fatal("recovery root unavailable")
			}
			defer window.handle.Close()
			raw := samplePNG(t)
			path := writeSourceImage(t, home, "current", "ig.png", string(raw))
			image, ok := window.completedPNG("current", 0)
			if !ok {
				t.Fatal("fixture not verified")
			}
			root, err := os.OpenRoot(window.root)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			thread, err := root.OpenRoot("current")
			if err != nil {
				t.Fatal(err)
			}
			defer thread.Close()
			if !image.matchesSource() {
				t.Fatal("fixture changed before cleanup")
			}
			// Replace the directory *after* the last source check. A hard link has
			// the same file identity and digest, but is not this thread's entry.
			moved := filepath.Dir(path)
			if mode == "root" {
				moved = window.root
			}
			if err := os.Rename(moved, moved+".old"); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			replacement, err := os.Stat(filepath.Dir(path))
			if err != nil {
				t.Fatal(err)
			}
			original := filepath.Join(moved+".old", "ig.png")
			if mode == "root" {
				original = filepath.Join(moved+".old", "current", "ig.png")
			}
			if mode != "empty-thread" {
				if err := os.Link(original, path); err != nil {
					t.Skip("hard links unavailable")
				}
			}
			if err := image.removeVerifiedSource(root, thread, imageDigest(raw), nil); err != nil {
				t.Fatal(err)
			}
			if !sameDirectory(filepath.Dir(path), replacement) {
				t.Fatal("removed a replacement directory")
			}
			if mode != "empty-thread" && !matchesFile(path, raw) {
				t.Fatal("removed a replacement link")
			}
			if _, err := os.Stat(original); !os.IsNotExist(err) {
				t.Fatal("did not clean the verified entry")
			}
		})
	}
}

func TestReleaseKeepsOnlyCopyIfPublicationWasReplaced(t *testing.T) {
	for _, mode := range []string{"missing", "replaced", "identical"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			b := newDeliveryBatch()
			defer b.finish()
			target, err := b.protect(dir, false)
			if err != nil {
				t.Fatal(err)
			}
			out, err := target.reserveOutput()
			if err != nil {
				t.Fatal(err)
			}
			data := samplePNG(t)
			path, err := out.publish("result.png", data)
			if err != nil {
				out.release()
				t.Fatal(err)
			}
			if err := os.Remove(path); err != nil {
				out.release()
				t.Fatal(err)
			}
			other := []byte("keep")
			if mode == "identical" {
				other = data
			}
			if mode != "missing" {
				if err := os.WriteFile(path, other, 0600); err != nil {
					out.release()
					t.Fatal(err)
				}
			}
			out.release()
			if !matchesFile(filepath.Join(dir, out.initial.Name()), data) {
				t.Fatal("lost the verified reservation after the public entry changed")
			}
			if mode != "missing" && !matchesFile(path, other) {
				t.Fatal("changed replacement")
			}
		})
	}
}

func TestCodexKeepsSourceWhenVerifiedDeliveryChanges(t *testing.T) {
	for _, mode := range []string{"missing", "identical", "edited"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			window := beginRecovery(home)
			if window.handle == nil {
				t.Fatal("recovery unavailable")
			}
			defer window.handle.Close()
			raw := samplePNG(t)
			source := writeSourceImage(t, home, "current", "ig.png", string(raw))
			img, ok := window.completedPNG("current", 0)
			if !ok {
				t.Fatal("invalid fixture")
			}
			path := filepath.Join(t.TempDir(), "delivered.png")
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			info := verifiedCopy(path, raw)
			if info == nil {
				t.Fatal("delivery verification failed")
			}
			if mode == "edited" {
				modified := bytes.Clone(raw)
				modified[0] ^= 1
				if err := os.WriteFile(path, modified, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Rename(path, path+".old"); err != nil {
					t.Fatal(err)
				}
				if mode == "identical" {
					if err := os.WriteFile(path, raw, 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := img.cleanup(path, info); !errors.Is(err, errOutputChanged) || !matchesFile(source, raw) {
				t.Fatal("cleaned source after delivery changed")
			}
		})
	}
}
