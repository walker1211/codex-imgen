package backend

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/walker1211/codex-imgen/internal/config"
	"github.com/walker1211/codex-imgen/internal/files"
	"github.com/walker1211/codex-imgen/internal/parser"
)

func TestImagesAPIRequestedFormatDiffers(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 1)), nil); err != nil {
		t.Fatal(err)
	}
	jpg := buf.Bytes()
	// Static 2x1 samples encoded with cwebp, with and without lossless mode.
	lossless, _ := base64.StdEncoding.DecodeString("UklGRh4AAABXRUJQVlA4TBEAAAAvAQAAAAdQmkrUqv+BiOh/AAA=")
	lossy, _ := base64.StdEncoding.DecodeString("UklGRjIAAABXRUJQVlA4ICYAAACQAQCdASoCAAEAAgA0JYgCdLoAA5gA/vd+L8UApHDnfm+x7McAAA==")
	largeJPEG := bytes.Clone(jpg)
	sof := bytes.Index(largeJPEG, []byte{0xff, 0xc0})
	if sof < 0 {
		t.Fatal("missing JPEG header")
	}
	binary.BigEndian.PutUint32(largeJPEG[sof+5:], 5000<<16|5000)
	largeWebP := bytes.Clone(lossless)
	binary.LittleEndian.PutUint32(largeWebP[21:], 4999<<14|4999)
	invalidFrame := bytes.Clone(lossless)
	clear(invalidFrame[25:])
	for _, tc := range []struct {
		name, ext string
		data      []byte
	}{
		{"png", ".png", samplePNG(t)}, {"jpeg", ".jpg", jpg}, {"webp", ".webp", lossy}, {"lossless", ".webp", lossless},
		{"png-signature-only", "", samplePNG(t)[:8]},
		{"truncated-jpeg", "", jpg[:len(jpg)-2]}, {"truncated-webp", "", lossless[:len(lossless)-1]},
		{"corrupt-webp", "", invalidFrame}, {"oversized-jpeg", "", largeJPEG}, {"oversized-webp", "", largeWebP},
		{"joined-jpeg", "", bytes.Repeat(jpg, 2)}, {"joined-png", "", bytes.Repeat(samplePNG(t), 2)},
		{"unsupported", "", []byte("GIF89a")}, {"truncated-png", "", samplePNG(t)[:33]},
	} {
		t.Run("references/"+tc.name, func(t *testing.T) {
			checkAPIReference(t, tc.data, tc.ext)
		})
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil || body["output_format"] != "png" {
					t.Error("PNG request changed")
				}
				if err := json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": tc.data}}, "usage": map[string]int{"total_tokens": 7}}); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			dir := filepath.Join(t.TempDir(), "输出 #100%")
			g, err := NewImagesAPI(server.URL, "test-only", config.ImageOptions{Model: "m"}, dir, "", 0)
			if err != nil {
				t.Fatal(err)
			}
			got, err := g.Generate(t.Context(), GenerateRequest{Prompt: "test"})
			entries, listErr := os.ReadDir(dir)
			if calls.Load() != 1 || listErr != nil {
				t.Fatal("unexpected request count or unreadable directory")
			}
			if tc.ext == "" {
				if !errors.Is(err, ErrImagesAPI) || Retryable(err) || len(entries) != 0 {
					t.Fatal("invalid image was accepted, retried or left on disk")
				}
				return
			}
			parsed, parseErr := parser.ExtractImageResult("Saved to: "+got.URI, "")
			if err != nil || parseErr != nil || parsed.Path != got.Path || filepath.Ext(got.Path) != tc.ext || len(entries) != 1 || got.Usage == nil || got.Usage.TotalTokens != 7 {
				t.Fatal("incorrect output format or usage")
			}
			if _, _, managed := files.ParseCodexDelivery(filepath.Base(got.Path)); managed || !files.ValidImageFile(got.Path) || !strings.HasSuffix(got.Path, "-"+imageDigest(tc.data)+tc.ext) {
				t.Fatal("expected a verified API delivery outside Codex retention")
			}
			if data, err := os.ReadFile(got.Path); err != nil || !bytes.Equal(data, tc.data) {
				t.Fatal("original bytes lost")
			}
		})
	}
}

func checkAPIReference(t *testing.T, data []byte, ext string) {
	t.Helper()
	in, out := t.TempDir(), t.TempDir()
	first, last := filepath.Join(in, "first.png"), filepath.Join(in, "private.bin")
	raw := samplePNG(t)
	if err := os.WriteFile(first, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(last, data, 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.ParseMultipartForm(1<<20) != nil || len(r.MultipartForm.File["image[]"]) != 2 {
			t.Error("expected both references")
			return
		}
		item := r.MultipartForm.File["image[]"][1]
		if item.Filename != "input-2"+ext || item.Header.Get("Content-Type") != http.DetectContentType(data) {
			t.Error("incorrect reference format")
		}
		f, err := item.Open()
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		if uploaded, err := io.ReadAll(f); err != nil || !bytes.Equal(data, uploaded) {
			t.Error("uploaded bytes changed")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": raw}}})
	}))
	defer server.Close()
	gen, err := NewImagesAPI(server.URL, "test", config.ImageOptions{Model: "test"}, out, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := gen.Generate(t.Context(), GenerateRequest{Prompt: "edit", Images: []string{first, last}})
	if ext != "" {
		if err != nil || calls.Load() != 1 || !matchesFile(got.Path, raw) {
			t.Fatal("valid edit failed")
		}
		return
	}
	entries, readErr := os.ReadDir(out)
	if !errors.Is(err, ErrImagesAPI) || Retryable(err) || strings.Contains(err.Error(), "private") || calls.Load() != 0 || readErr != nil || len(entries) != 0 {
		t.Fatal("invalid final reference was sent, retryable or left output")
	}
}
