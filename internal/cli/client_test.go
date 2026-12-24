package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	api "github.com/walker1211/codex-imgen/internal/api"
	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/files"
)

type partialSnapshotWriter struct{ file *os.File }

func (w partialSnapshotWriter) Write(p []byte) (int, error) {
	n, err := w.file.Write(p[:len(p)/2])
	if err != nil {
		return n, err
	}
	return n, io.ErrShortWrite
}

func TestSubmitRollbackRemovesPartialSnapshot(t *testing.T) {
	c := Client{ImageInputDir: t.TempDir()}
	f, err := os.CreateTemp(c.ImageInputDir, "input-*")
	if err != nil {
		t.Fatal(err)
	}
	_, digest, copyErr := files.CopySnapshot(partialSnapshotWriter{f}, strings.NewReader("abcdefgh"))
	info, statErr := f.Stat()
	if f.Close() != nil || statErr != nil || info.Size() != 4 || copyErr != io.ErrShortWrite {
		t.Fatal("did not simulate partial write")
	}
	parent, err := os.Stat(c.ImageInputDir)
	if err != nil {
		t.Fatal(err)
	}
	c.discardSnapshot(stagedImage{info, parent, digest})
	if _, err := os.Lstat(f.Name()); !os.IsNotExist(err) {
		t.Fatal("failed staging left a partial snapshot")
	}
}

func TestClientSubmitCommandPrintsJobID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"data": map[string]any{
				"job_id": "job_123",
				"status": "queued",
			},
		})
	}))
	defer server.Close()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := App{Stdout: stdout, Stderr: stderr, Client: &Client{BaseURL: server.URL}}
	code := app.Run(context.Background(), []string{"submit", "--count", "4", "draw a dragon"})
	if code != 0 {
		t.Fatalf("code = %d", code)
	}
	if got := stdout.String(); got == "" {
		t.Fatal("expected output")
	}
}

func TestClientStatusCommandPrintsJobStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"data": map[string]any{
				"job_id":    "job_123",
				"status":    "completed",
				"count":     1,
				"completed": 1,
				"failed":    0,
				"images":    []map[string]any{{"index": 1, "status": "done", "path": "/tmp/1.png"}},
			},
		})
	}))
	defer server.Close()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := App{Stdout: stdout, Stderr: stderr, Client: &Client{BaseURL: server.URL}}
	code := app.Run(context.Background(), []string{"status", "job_123"})
	if code != 0 {
		t.Fatalf("code = %d", code)
	}
	if got := stdout.String(); got != "/tmp/1.png\n" {
		t.Fatalf("stdout = %q", got)
	}
}

func TestClientStatusCommandPrintsJobStateWithoutPaths(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"data": map[string]any{
				"job_id":    "job_123",
				"status":    "running",
				"count":     2,
				"completed": 0,
				"failed":    0,
				"images":    []map[string]any{{"index": 1, "status": "running"}, {"index": 2, "status": "queued"}},
			},
		})
	}))
	defer server.Close()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := App{Stdout: stdout, Stderr: stderr, Client: &Client{BaseURL: server.URL}}
	code := app.Run(context.Background(), []string{"status", "job_123"})
	if code != 0 {
		t.Fatalf("code = %d", code)
	}
	if got := stdout.String(); got != "job_123 running\n" {
		t.Fatalf("stdout = %q", got)
	}
}

func TestClientListCommandPrintsJobs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":   true,
			"data": []map[string]any{{"job_id": "job_1", "status": "queued", "count": 2, "completed": 0, "failed": 0}},
		})
	}))
	defer server.Close()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := App{Stdout: stdout, Stderr: stderr, Client: &Client{BaseURL: server.URL}}
	code := app.Run(context.Background(), []string{"list"})
	if code != 0 {
		t.Fatalf("code = %d", code)
	}
	if got := stdout.String(); got == "" {
		t.Fatal("expected output")
	}
}

func TestClientCancelCommandPrintsJobID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":   true,
			"data": map[string]any{"job_id": "job_1", "status": "cancelled"},
		})
	}))
	defer server.Close()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := App{Stdout: stdout, Stderr: stderr, Client: &Client{BaseURL: server.URL}}
	code := app.Run(context.Background(), []string{"cancel", "job_1"})
	if code != 0 {
		t.Fatalf("code = %d", code)
	}
	if got := stdout.String(); got != "job_1\n" {
		t.Fatalf("stdout = %q", got)
	}
}

func TestClientSubmitJSONCommandPrintsEnvelope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"data": map[string]any{
				"job_id": "job_123",
				"status": "queued",
			},
		})
	}))
	defer server.Close()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := App{Stdout: stdout, Stderr: stderr, Client: &Client{BaseURL: server.URL}}
	code := app.Run(context.Background(), []string{"submit", "--json", "--count", "4", "draw a dragon"})
	if code != 0 {
		t.Fatalf("code = %d", code)
	}
	if got := stdout.String(); got == "job_123\n" || got == "" {
		t.Fatalf("stdout = %q", got)
	}
}

func TestClientStatusCommandPrintsErrorForMissingJob(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":    false,
			"error": map[string]any{"code": "not_found", "message": "job not found"},
		})
	}))
	defer server.Close()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	app := App{Stdout: stdout, Stderr: stderr, Client: &Client{BaseURL: server.URL}}
	code := app.Run(context.Background(), []string{"status", "missing"})
	if code != 1 {
		t.Fatalf("code = %d", code)
	}
	if got := stderr.String(); got == "" {
		t.Fatal("expected stderr output")
	}
}

func TestClientSubmitRequestIncludesImages(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req api.CreateJobRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("Decode returned error: %v", err)
		}
		if len(req.Images) != 2 {
			t.Fatalf("images = %v", req.Images)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"job_id": "job_123", "status": "queued"}})
	}))
	defer server.Close()

	_, err := (&Client{BaseURL: server.URL}).CreateJob(context.Background(), "draw a dragon", []string{"/tmp/1.png", "/tmp/2.png"}, 1, 1)
	if err != nil {
		t.Fatalf("CreateJob returned error: %v", err)
	}
}

func TestClientSubmitStagesImagesIntoInputDir(t *testing.T) {
	source := filepath.Join(t.TempDir(), "ref.png")
	if err := os.WriteFile(source, []byte("png"), 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	inputDir := t.TempDir()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req api.CreateJobRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("Decode returned error: %v", err)
		}
		if len(req.Images) != 1 {
			t.Fatalf("images = %v", req.Images)
		}
		if !filepath.IsLocal(req.Images[0]) {
			t.Fatalf("image path should be relative to input dir: %v", req.Images)
		}
		if _, err := os.Stat(filepath.Join(inputDir, req.Images[0])); err != nil {
			t.Fatalf("staged image missing: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"job_id": "job_123", "status": "queued"}})
	}))
	defer server.Close()

	_, err := (&Client{BaseURL: server.URL, ImageInputDir: inputDir}).CreateJob(context.Background(), "draw a dragon", []string{source}, 1, 1)
	if err != nil {
		t.Fatalf("CreateJob returned error: %v", err)
	}
}

func TestStageImagesRejectsBlankPathsBeforeStaging(t *testing.T) {
	source := filepath.Join(t.TempDir(), "ref.png")
	if err := os.WriteFile(source, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	stagingDir := filepath.Join(t.TempDir(), "inputs")
	for _, dir := range []string{"", stagingDir} {
		client := Client{ImageInputDir: dir}
		for _, images := range [][]string{{""}, {source, " \t"}} {
			if _, _, err := client.stageImages(t.Context(), images); err == nil {
				t.Error("accepted blank reference image")
			}
		}
	}
	if _, err := os.Stat(stagingDir); !os.IsNotExist(err) {
		t.Error("staging started before reference paths were checked")
	}
}

func TestStagingSamePathKeepsEarlierSnapshot(t *testing.T) {
	client := Client{ImageInputDir: t.TempDir()}
	source := filepath.Join(t.TempDir(), "ref.png")
	var names []string
	for _, content := range []string{"original", "replacement"} {
		if err := os.WriteFile(source, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		staged, _, err := client.stageImages(t.Context(), []string{source})
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, staged[0])
	}
	for i, name := range names {
		data, err := os.ReadFile(filepath.Join(client.ImageInputDir, name))
		if err != nil || string(data) != []string{"original", "replacement"}[i] {
			t.Fatal("staged snapshot overwritten")
		}
	}
}

func TestSubmitPinsLaterReferencesBeforeFirstCopy(t *testing.T) {
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	b := backend.BuiltinCodex{Runner: &batchRunner{png: raw.Bytes()}, CodexHome: t.TempDir(), DeliveryDir: t.TempDir(), DeliveryMaxFiles: 1}
	old, err := b.Generate(t.Context(), backend.GenerateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(t.TempDir(), "first.png")
	if err := os.WriteFile(first, raw.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	refs, err := openStageInputs(t.Context(), []string{first, old.Path})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStageInputs(refs)
	c := Client{ImageInputDir: t.TempDir()}
	if _, err := c.stageImage(refs[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Generate(t.Context(), backend.GenerateRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old.Path); err != nil {
		t.Fatal("later reference removed during staging")
	}
	info, err := c.stageImage(refs[1])
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(c.ImageInputDir, info.Name())); err != nil || !bytes.Equal(data, raw.Bytes()) {
		t.Fatal("snapshot does not match reference")
	}
	closeStageInputs(refs)
	if _, _, err := c.stageImages(t.Context(), []string{old.Path, filepath.Join(t.TempDir(), "missing.png")}); err == nil {
		t.Fatal("accepted missing reference")
	}
	if _, err := b.Generate(t.Context(), backend.GenerateRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old.Path); !os.IsNotExist(err) {
		t.Fatal("staging left the reference pinned")
	}
}

func TestSubmitRollsBackOnlyUnsubmittedSnapshots(t *testing.T) {
	inputDir := t.TempDir()
	source := filepath.Join(t.TempDir(), "ref.png")
	long := filepath.Join(t.TempDir(), "x."+strings.Repeat("a", 250))
	for _, path := range []string{source, long} {
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Server accepted the request but the client did not receive its result.
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	c := Client{BaseURL: server.URL, ImageInputDir: inputDir}
	if _, err := c.CreateJob(t.Context(), "fixture", []string{source}, 1, 1); err == nil {
		t.Fatal("expected incomplete response")
	}
	before, err := os.ReadDir(inputDir)
	if err != nil || len(before) != 1 {
		t.Fatal("discarded snapshot after ambiguous submission")
	}
	if _, _, err := c.stageImages(t.Context(), []string{source, long}); err == nil {
		t.Fatal("expected second snapshot to exceed name limit")
	}
	after, err := os.ReadDir(inputDir)
	if err != nil || len(after) != 1 || after[0].Name() != before[0].Name() {
		t.Fatal("failed staging left snapshots or removed a submitted one")
	}
}

func TestSubmitFailureDoesNotExposeServiceOrStagingDetails(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "private.png")
	if err := os.WriteFile(source, []byte("fixture"), 0600); err != nil {
		t.Fatal("cannot write fixture")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(api.Envelope{Error: &api.APIError{Code: "job_finished", Message: "private response"}})
	}))
	defer server.Close()
	for _, tc := range []struct {
		client Client
		path   string
		want   string
	}{
		{Client{BaseURL: server.URL}, "", "HTTP 409"},
		{Client{BaseURL: "http://private invalid"}, "", "invalid service request"},
		{Client{BaseURL: server.URL, ImageInputDir: source}, source, "image staging failed"},
		{Client{BaseURL: server.URL, ImageInputDir: dir}, filepath.Join(dir, "private-missing.png"), "image staging failed"},
	} {
		var out, errOut bytes.Buffer
		app := App{Client: &tc.client, Stdout: &out, Stderr: &errOut}
		args := []string{"submit", "--json"}
		if tc.path != "" {
			args = append(args, "--image", tc.path)
		}
		if app.Run(t.Context(), append(args, "fixture")) != 1 || out.Len() != 0 || !strings.Contains(errOut.String(), tc.want) ||
			strings.Contains(errOut.String(), "private") || strings.Contains(errOut.String(), dir) {
			t.Errorf("expected safe submit error containing %q", tc.want)
		}
	}
}

func TestSubmitDiscardsSnapshotsOnlyAfterDefiniteRejection(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source.png")
	if err := os.WriteFile(source, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		code     int
		response string
		discard  bool
	}{
		{"invalid address", 0, "", true},
		{"authentication", 401, "unauthorized", true},
		{"capacity", 429, `{"ok":false,"error":{"code":"reference_capacity"}}`, true},
		{"bad input", 400, `{"ok":false,"error":{"code":"invalid_argument"}}`, true},
		{"other capacity", 429, `{"ok":false,"error":{"code":"unknown"}}`, false},
		{"invalid reply", 429, `{"ok":false,"error":{"code":"reference_capacity"}}{}`, false},
		{"conflicting reply", 429, `{"ok":true,"ok":false,"error":{"code":"reference_capacity"}}`, false},
		{"possible job", 429, `{"ok":false,"data":{"job_id":"job"},"error":{"code":"reference_capacity"}}`, false},
		{"unknown bad request", 400, "unavailable", false},
		{"server error", 500, `{"ok":false,"error":{"code":"reference_capacity"}}`, false},
		{"redirect", 307, "", false},
		{"broken success", 200, `{"ok":true,"data":null}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.code == 0 {
					t.Error("invalid address dispatched")
					return
				}
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, tc.response)
			}))
			defer srv.Close()
			c := Client{BaseURL: srv.URL, ImageInputDir: t.TempDir()}
			if tc.code == 0 {
				c.BaseURL = "://"
			}
			for range 2 {
				if _, err := c.CreateJob(t.Context(), "fixture", []string{source}, 1, 1); err == nil {
					t.Fatal("reported success")
				}
			}
			want := 2
			if tc.discard {
				want = 0
			}
			entries, err := os.ReadDir(c.ImageInputDir)
			if err != nil || len(entries) != want || (tc.code != 0 && calls.Load() != 2) {
				t.Fatalf("unexpected staging outcome, copies=%d requests=%d", len(entries), calls.Load())
			}
		})
	}
}

func TestSubmitRejectionKeepsReplacedSnapshot(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(t.TempDir(), "input.png")
	if err := os.WriteFile(source, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req api.CreateJobRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Images) != 2 {
			t.Error("missing staged references")
			return
		}
		p := filepath.Join(dir, req.Images[0])
		if os.Rename(p, filepath.Join(dir, "old")) != nil || os.WriteFile(p, []byte("unrelated"), 0600) != nil {
			t.Error("could not replace staged file")
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL, ImageInputDir: dir}
	if _, err := c.CreateJob(t.Context(), "fixture", []string{source, source}, 1, 1); err == nil {
		t.Fatal("accepted unauthorized job")
	}
	files, err := filepath.Glob(filepath.Join(dir, "input-*"))
	if err != nil || len(files) != 1 {
		t.Fatal("rollback did not remove only the original snapshot")
	}
	if data, err := os.ReadFile(files[0]); err != nil || string(data) != "unrelated" {
		t.Fatal("replacement changed")
	}
}

func TestSubmitKeepsSnapshotWhenRequestCancelledAfterDispatch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		cancel()
		<-r.Context().Done()
	}))
	defer srv.Close()
	dir := t.TempDir()
	source := filepath.Join(t.TempDir(), "input.png")
	if err := os.WriteFile(source, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	c := Client{BaseURL: srv.URL, ImageInputDir: dir}
	if _, err := c.CreateJob(ctx, "fixture", []string{source}, 1, 1); err == nil {
		t.Fatal("reported success after cancellation")
	}
	snapshots, err := os.ReadDir(dir)
	if err != nil || len(snapshots) != 1 || calls.Load() != 1 {
		t.Fatal("lost snapshot or replayed after cancellation")
	}
}

func TestSubmitRollbackKeepsPhysicalDirectory(t *testing.T) {
	base, real := t.TempDir(), t.TempDir()
	for _, dir := range []string{filepath.Join(base, "inputs"), filepath.Join(real, "sub")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(base, "link")
	if os.Symlink(filepath.Join(real, "sub"), link) != nil {
		t.Skip("symlinks unavailable")
	}
	source := filepath.Join(base, "ref.png")
	if err := os.WriteFile(source, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	c := Client{ImageInputDir: link + "/../inputs"}
	names, rollback, err := c.stageImages(t.Context(), []string{source})
	if err != nil || len(names) != 1 {
		t.Fatal("could not stage through alias")
	}
	path := filepath.Join(real, "inputs", names[0])
	if _, err := os.Stat(path); err != nil {
		t.Fatal("lost physical directory")
	}
	other := filepath.Join(base, "inputs", names[0])
	if os.Remove(link) != nil || os.WriteFile(other, []byte("unrelated"), 0600) != nil {
		t.Fatal("could not change alias")
	}
	rollback()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("snapshot survived rollback")
	}
	if got, err := os.ReadFile(other); err != nil || string(got) != "unrelated" {
		t.Fatal("unrelated file changed")
	}
}

func TestSubmitRejectionKeepsSameSizeEdit(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(t.TempDir(), "source.png")
	if err := os.WriteFile(src, []byte("initial"), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req api.CreateJobRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Images) != 1 {
			t.Error("missing staged image")
			return
		}
		path := filepath.Join(dir, req.Images[0])
		before, err := os.Stat(path)
		if err != nil || os.WriteFile(path, []byte("changed"), 0600) != nil ||
			os.Chtimes(path, before.ModTime(), before.ModTime()) != nil {
			t.Error("failed to edit staged image")
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	c := Client{BaseURL: server.URL, ImageInputDir: dir}
	if _, err := c.CreateJob(t.Context(), "fixture", []string{src}, 1, 1); !api.RequestRejected(err) {
		t.Fatal("expected rejection")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal("rollback removed the in-place edit")
	}
	if data, err := os.ReadFile(filepath.Join(dir, files[0].Name())); err != nil || string(data) != "changed" {
		t.Fatal("edit lost")
	}
}

func TestSubmitDiscardsSnapshotOnInitialDialFailure(t *testing.T) {
	src := filepath.Join(t.TempDir(), "source.png")
	if err := os.WriteFile(src, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	c := Client{BaseURL: server.URL, ImageInputDir: t.TempDir()}
	if _, err := c.CreateJob(t.Context(), "fixture", []string{src}, 1, 1); err == nil || err.Error() != "service request failed" {
		t.Fatal("expected safe connection error")
	}
	if entries, err := os.ReadDir(c.ImageInputDir); err != nil || len(entries) != 0 {
		t.Fatal("never submitted but left a snapshot")
	}
}

func TestSubmitRollbackSkipsReplacedDirectoryWithHardLink(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "reference.png")
	if err := os.WriteFile(src, []byte("reference"), 0600); err != nil {
		t.Fatal(err)
	}
	c := Client{ImageInputDir: filepath.Join(base, "staged")}
	names, rollback, err := c.stageImages(t.Context(), []string{src})
	if err != nil || len(names) != 1 {
		t.Fatal("snapshot not created")
	}
	original := filepath.Join(base, "original")
	if err := os.Rename(c.ImageInputDir, original); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(c.ImageInputDir, 0700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(c.ImageInputDir, names[0])
	if err := os.Link(filepath.Join(original, names[0]), other); err != nil {
		t.Skip("hard links unavailable")
	}
	rollback()
	if b, err := os.ReadFile(other); err != nil || string(b) != "reference" {
		t.Fatal("rollback removed a link in another directory")
	}
}
