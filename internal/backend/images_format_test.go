package backend

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/walker1211/codex-imgen/internal/config"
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
		{"jpeg", ".jpg", jpg}, {"webp", ".webp", lossy}, {"lossless", ".webp", lossless},
		{"truncated-jpeg", "", jpg[:len(jpg)-2]}, {"truncated-webp", "", lossless[:len(lossless)-1]},
		{"corrupt-webp", "", invalidFrame}, {"oversized-jpeg", "", largeJPEG}, {"oversized-webp", "", largeWebP},
		{"joined-jpeg", "", bytes.Repeat(jpg, 2)}, {"joined-png", "", bytes.Repeat(samplePNG(t), 2)},
		{"unsupported", "", []byte("GIF89a")}, {"truncated-png", "", samplePNG(t)[:33]},
	} {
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
			dir := t.TempDir()
			g, err := NewImagesAPI(server.URL, "test-only", config.ImageOptions{Model: "m"}, dir, "", 0)
			if err != nil {
				t.Fatal(err)
			}
			got, err := g.Generate(t.Context(), GenerateRequest{Prompt: "test"})
			files, listErr := os.ReadDir(dir)
			if calls.Load() != 1 || listErr != nil {
				t.Fatal("unexpected request count or unreadable directory")
			}
			if tc.ext == "" {
				if !errors.Is(err, ErrImagesAPI) || Retryable(err) || len(files) != 0 {
					t.Fatal("invalid image was accepted, retried or left on disk")
				}
				return
			}
			if err != nil || filepath.Ext(got.Path) != tc.ext || !strings.HasSuffix(got.URI, tc.ext) || len(files) != 1 || got.Usage == nil || got.Usage.TotalTokens != 7 {
				t.Fatal("incorrect output format or usage")
			}
			if data, err := os.ReadFile(got.Path); err != nil || !bytes.Equal(data, tc.data) {
				t.Fatal("original bytes lost")
			}
		})
	}
}
