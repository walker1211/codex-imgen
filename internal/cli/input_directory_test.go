package cli

import (
	"bytes"
	"encoding/json"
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

	"github.com/walker1211/codex-imgen/internal/api"
	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/config"
	"github.com/walker1211/codex-imgen/internal/service"
	"github.com/walker1211/codex-imgen/internal/store"
)

func TestSubmitThroughSymlinkParentUsesPhysicalDirectory(t *testing.T) {
	base := t.TempDir()
	t.Chdir(base)
	t.Setenv("HOME", base)
	t.Setenv("USERPROFILE", base)
	if err := os.MkdirAll("real/sub", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir("inputs", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "real", "sub"), "link"); err != nil {
		t.Skip("symlinks unavailable")
	}
	if err := os.WriteFile("test.yaml", []byte("storage:\n  image_input_dir: ~/link/../inputs\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load("test.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewGray(image.Rect(0, 0, 2, 1))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("ref.png", raw.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		f, _, err := r.FormFile("image")
		if err != nil {
			t.Error("no reference")
			return
		}
		defer f.Close()
		got, err := io.ReadAll(f)
		if err != nil || !bytes.Equal(got, raw.Bytes()) {
			t.Error("wrong reference")
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": raw.Bytes()}}})
	}))
	defer upstream.Close()
	input := cfg.Storage.ImageInputDir
	g, err := backend.NewImagesAPI(upstream.URL, "fixture", config.ImageOptions{Model: "test"}, t.TempDir(), input, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.OpenService(filepath.Join(base, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := &service.Service{Store: db, ImageInputDir: input, Generator: g}
	srv := httptest.NewServer(api.NewServer(svc))
	defer srv.Close()
	c := Client{BaseURL: srv.URL, ImageInputDir: input}
	job, err := c.CreateJob(t.Context(), "fixture", []string{"ref.png"}, 1, 1)
	if err != nil {
		t.Fatal("staged image rejected")
	}
	deadline := time.Now().Add(3 * time.Second)
	for svc.Active(job.JobID) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	j, err := svc.GetJob(job.JobID)
	if err != nil || j.Completed != 1 || calls.Load() != 1 {
		t.Fatal("reference not delivered exactly once")
	}
	if files, err := os.ReadDir("inputs"); err != nil || len(files) != 0 {
		t.Fatal("wrote into unrelated input directory")
	}
	if files, err := os.ReadDir("real/inputs"); err != nil || len(files) != 1 {
		t.Fatal("snapshot missing from configured directory")
	}
}
