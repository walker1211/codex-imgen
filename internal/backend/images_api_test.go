package backend

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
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
	"time"

	"github.com/walker1211/codex-imgen/internal/config"
)

func samplePNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 1))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestImagesAPIRequestAndPrivateDelivery(t *testing.T) {
	raw := samplePNG(t)
	in := t.TempDir()
	file := filepath.Join(in, "private-name.png")
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, base string
		images     []string
	}{
		{"generate", "", nil}, {"single edit", "/v1/", []string{file}}, {"multi edit", "/prefix/v1", []string{file, file}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer test-only" || r.Method != "POST" {
					t.Error("missing authentication or wrong method")
				}
				if len(tc.images) == 0 {
					var body map[string]any
					if r.URL.Path != "/v1/images/generations" || json.NewDecoder(r.Body).Decode(&body) != nil || body["n"] != float64(1) || body["model"] != "image-test" || body["prompt"] != "paper boat" || body["quality"] != "high" || body["size"] != "1024x1024" || body["output_format"] != "png" || body["stream"] != nil {
						t.Error("incorrect generation request")
					}
				} else {
					key := "image"
					expected := "/v1/images/edits"
					if len(tc.images) > 1 {
						key = "image[]"
						expected = "/prefix" + expected
					}
					if r.URL.Path != expected || r.ParseMultipartForm(1<<20) != nil || r.FormValue("prompt") != "paper boat" || r.FormValue("model") != "image-test" || r.FormValue("quality") != "high" || len(r.MultipartForm.File[key]) != len(tc.images) || len(r.MultipartForm.File["mask"]) != 0 {
						t.Error("incorrect edit request")
						return
					}
					for _, f := range r.MultipartForm.File[key] {
						if strings.Contains(f.Filename, "private-name") || f.Header.Get("Content-Type") != "image/png" {
							t.Error("unsafe upload")
						}
						h, err := f.Open()
						if err != nil {
							t.Error(err)
							return
						}
						data, err := io.ReadAll(h)
						h.Close()
						if err != nil || !bytes.Equal(data, raw) {
							t.Error("reference bytes changed")
						}
					}
				}
				if err := json.NewEncoder(w).Encode(map[string]any{
					"data":  []any{map[string]string{"b64_json": base64.StdEncoding.EncodeToString(raw)}},
					"usage": map[string]any{"input_tokens": 30, "output_tokens": 824, "total_tokens": 854, "input_tokens_details": map[string]int{"text_tokens": 20, "image_tokens": 10}, "private": "should-not-leak"},
				}); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			g, err := NewImagesAPI(server.URL+tc.base, "test-only", config.ImageOptions{Model: "image-test", Size: "1024x1024", Quality: "high"}, t.TempDir(), in, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			result, err := g.Generate(t.Context(), GenerateRequest{Prompt: "paper boat", Images: tc.images})
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(result.Path)
			if err != nil || !bytes.Equal(b, raw) || result.RawOutput != "" || result.Usage == nil || result.Usage.TotalTokens != 854 || result.Usage.InputDetails.ImageTokens != 10 {
				t.Fatal("invalid image result or counters")
			}
			encoded, _ := json.Marshal(result)
			if bytes.Contains(encoded, []byte("should-not-leak")) {
				t.Fatal("upstream metadata escaped")
			}
		})
	}
}

func TestImagesAPIFailsClosed(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/redirect/v1/images/generations":
			w.Header().Set("Location", "/target")
			w.WriteHeader(307)
		case "/failure/v1/images/generations":
			http.Error(w, "private-error", 429)
		case "/invalid/v1/images/generations":
			_, _ = io.WriteString(w, `{"data":[{"b64_json":"YWJj"}]}`)
		case "/url/v1/images/generations":
			_, _ = io.WriteString(w, `{"data":[{"url":"private-target"}]}`)
		case "/timeout/v1/images/generations":
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	for _, mode := range []string{"redirect", "failure", "invalid", "url", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			calls.Store(0)
			dir := t.TempDir()
			g, err := NewImagesAPI(server.URL+"/"+mode, "private-key", config.ImageOptions{Model: "m"}, dir, "", 250*time.Millisecond)
			if err != nil {
				t.Fatal(err)
			}
			_, err = g.Generate(t.Context(), GenerateRequest{Prompt: "private-prompt"})
			if !errors.Is(err, ErrImagesAPI) || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), server.URL) || calls.Load() != 1 {
				t.Fatal("unsafe error or repeated request")
			}
			if mode == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("missing timeout")
			}
			if files, _ := os.ReadDir(dir); len(files) != 0 {
				t.Fatal("partial output left on disk")
			}
		})
	}
}

func TestImagesAPILocalGuards(t *testing.T) {
	for _, base := range []string{"", "http://example.invalid", "https://example.invalid/?secret=bad", "https://user:pass@example.invalid", "https://example.invalid/#fragment"} {
		if _, err := NewImagesAPI(base, "k", config.ImageOptions{Model: "m"}, t.TempDir(), "", 0); err == nil {
			t.Fatal("invalid endpoint accepted")
		}
	}
	root := t.TempDir()
	out := filepath.Join(t.TempDir(), "other.png")
	if err := os.WriteFile(out, samplePNG(t), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out, filepath.Join(root, "link.png")); err != nil {
		t.Skip("symlinks unavailable")
	}
	g, err := NewImagesAPI("https://example.invalid", "k", config.ImageOptions{Model: "m"}, t.TempDir(), root, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"link.png", out, "../other.png"} {
		ctx, release := WithDeliveryBatch(t.Context())
		defer release()
		if err = g.protectInputs(ctx, []string{p}); err == nil {
			t.Fatal("read outside staging root")
		}
	}
	t.Setenv("IMGEN_OPENAI_API_KEY", "private-key")
	t.Setenv("IMGEN_RELAY_API_KEY", "private-key")
	if strings.Contains(strings.Join(codexEnvironment(), "\n"), "private-key") {
		t.Fatal("Codex inherited image keys")
	}
}

func TestCodexPruningPreservesPaidOutputsAndWrites(t *testing.T) {
	dir := t.TempDir()
	files := []string{"imgen-abc.png", ".imgen-123.part", "a.png", "b.png", "notes.txt", "imgen-abc.jpg", "imgen-abc.webp", ".codex-123.part"}
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneDeliveryDir(dir, 1); err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal("paid output removed")
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != len(files) {
		t.Fatal("unowned file removed")
	}
}

func TestInvalidMaskNeverSent(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	encode := func(name string, img image.Image) string {
		t.Helper()
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		return write(name, buf.Bytes())
	}
	raw := samplePNG(t)
	ref := write("private-ref.png", raw)
	broken := write("private-broken.png", raw[:len(raw)-8])
	opaque := encode("opaque.png", image.NewGray(image.Rect(0, 0, 2, 1)))
	other := encode("different.png", image.NewNRGBA(image.Rect(0, 0, 1, 1)))
	invalid := write("invalid.png", []byte("not png"))
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(400) }))
	defer server.Close()
	g, err := NewImagesAPI(server.URL, "test-only", config.ImageOptions{Model: "test"}, dir, "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		images []string
		mask   string
	}{
		{nil, ref}, {[]string{ref, ref}, ref}, {[]string{ref}, broken}, {[]string{broken}, ref},
		{[]string{ref}, opaque}, {[]string{ref}, other}, {[]string{ref}, invalid}, {[]string{ref}, filepath.Join(dir, "missing.png")},
	} {
		_, err := g.Generate(context.Background(), GenerateRequest{Prompt: "edit", Images: tc.images, Mask: tc.mask})
		if !errors.Is(err, ErrImagesAPI) || Retryable(err) || strings.Contains(err.Error(), dir) {
			t.Fatalf("unsafe mask failure: %v", err)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("sent invalid edit")
	}
}
