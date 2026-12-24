package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/walker1211/codex-imgen/internal/codex"
	"github.com/walker1211/codex-imgen/internal/config"
)

func pruneDeliveryDir(path string, maxFiles int) error {
	dir, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return pruneDeliveries(dir, maxFiles)
}

func TestReferenceSurvivesDifferentDeliveryDirectory(t *testing.T) {
	raw := samplePNG(t)
	for _, mode := range []string{"same", "other", "disabled", "alias"} {
		t.Run(mode, func(t *testing.T) {
			a := BuiltinCodex{CodexHome: t.TempDir(), Runner: fakeImageRunner(t, "original", raw), DeliveryDir: t.TempDir(), DeliveryMaxFiles: 1, CleanupSourceThreadDir: true}
			old, err := a.Generate(t.Context(), GenerateRequest{})
			if err != nil {
				t.Fatal(err)
			}
			input := old.Path
			b := BuiltinCodex{CodexHome: t.TempDir(), DeliveryDir: t.TempDir()}
			switch mode {
			case "same":
				b.DeliveryDir = a.DeliveryDir
			case "disabled":
				b.DeliveryDir = ""
			case "alias":
				input = filepath.Join(t.TempDir(), "input.png")
				if os.Symlink(old.Path, input) != nil {
					t.Skip("symlink unavailable")
				}
			}
			b.Runner = commandRunnerFunc(func(ctx context.Context, req codex.Request) (codex.RunResult, error) {
				a.Runner = fakeImageRunner(t, "concurrent", raw)
				if _, err := a.Generate(t.Context(), GenerateRequest{}); err != nil {
					t.Fatal(err)
				}
				if data, err := os.ReadFile(input); err != nil || !bytes.Equal(data, raw) {
					t.Fatal("reference pruned before read")
				}
				return fakeImageRunner(t, "reader", raw).Run(ctx, req)
			})
			if _, err := b.Generate(t.Context(), GenerateRequest{Images: []string{input}}); err != nil {
				t.Fatal(err)
			}
			a.Runner = fakeImageRunner(t, "after", raw)
			if _, err := a.Generate(t.Context(), GenerateRequest{}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(old.Path); !os.IsNotExist(err) {
				t.Fatal("reference remained pinned after return")
			}
		})
	}
}

func TestImagesAPIProtectsManagedInputAcrossCalls(t *testing.T) {
	raw := samplePNG(t)
	for _, mode := range []string{"sync", "service"} {
		t.Run(mode, func(t *testing.T) {
			a := BuiltinCodex{CodexHome: t.TempDir(), Runner: fakeImageRunner(t, "first", raw), DeliveryDir: t.TempDir(), DeliveryMaxFiles: 1}
			old, err := a.Generate(t.Context(), GenerateRequest{})
			if err != nil {
				t.Fatal(err)
			}
			in, path := "", old.Path
			if mode == "service" {
				in, path = a.DeliveryDir, filepath.Base(old.Path)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/images/edits" {
					t.Error("expected edit")
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": raw}}})
			}))
			defer server.Close()
			g, err := NewImagesAPI(server.URL, "fixture", config.ImageOptions{Model: "test"}, t.TempDir(), in, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			ctx, finish := WithDeliveryBatch(t.Context())
			defer finish()
			req := GenerateRequest{Images: []string{path}, Prompt: "edit"}
			if err := ProtectBatchInputs(ctx, g, req.Images); err != nil {
				t.Fatal(err)
			}
			if _, err := g.Generate(ctx, req); err != nil {
				t.Fatal(err)
			}
			a.Runner = fakeImageRunner(t, "second", raw)
			if _, err := a.Generate(t.Context(), GenerateRequest{}); err != nil {
				t.Fatal(err)
			}
			if _, err := g.Generate(ctx, req); err != nil {
				t.Fatal("second edit lost input")
			}
			finish()
			a.Runner = fakeImageRunner(t, "third", raw)
			if _, err := a.Generate(t.Context(), GenerateRequest{}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(old.Path); !os.IsNotExist(err) {
				t.Fatal("input still pinned")
			}
		})
	}
}

func TestCancelledReferenceRegistration(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	ctx, finish := WithDeliveryBatch(ctx)
	defer finish()
	cancel()
	if !errors.Is(ProtectBatchInputs(ctx, BuiltinCodex{}, []string{"test.png"}), context.Canceled) {
		t.Fatal("ignored cancellation")
	}
}

func TestSourceCleanupRespectsOtherReader(t *testing.T) {
	raw := samplePNG(t)
	b := BuiltinCodex{CodexHome: t.TempDir(), Runner: fakeImageRunner(t, "current", raw), DeliveryDir: t.TempDir(), CleanupSourceThreadDir: true}
	src := filepath.Join(b.CodexHome, "generated_images", "current", "ig_test.png")
	ctx, release := WithDeliveryBatch(t.Context())
	defer release()
	got, err := b.Generate(t.Context(), GenerateRequest{RecordPhase: func(phase string, _ time.Time, _ string) {
		if phase == "parser.completed" {
			if err := ProtectBatchInputs(ctx, BuiltinCodex{}, []string{src}); err != nil {
				t.Fatal(err)
			}
		}
	}})
	if err != nil || !matchesFile(src, raw) || !matchesFile(got.Path, raw) {
		t.Fatal("cleanup removed a pinned source or failed delivery")
	}
}

func TestRelativeDeliveryPersistsAbsolutePath(t *testing.T) {
	t.Chdir(t.TempDir())
	raw := samplePNG(t)
	b := BuiltinCodex{CodexHome: t.TempDir(), Runner: fakeImageRunner(t, "current", raw), DeliveryDir: "output"}
	got, err := b.Generate(t.Context(), GenerateRequest{})
	t.Chdir(t.TempDir())
	if err != nil || !filepath.IsAbs(got.Path) || !matchesFile(got.Path, raw) {
		t.Fatal("result depends on previous working directory")
	}
}
