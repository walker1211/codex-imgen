package backend

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/walker1211/codex-imgen/internal/config"
)

func TestImagesAPIOutcomeBeforeAccounting(t *testing.T) {
	image := samplePNG(t)
	b64 := base64.StdEncoding.EncodeToString(image)
	for _, tc := range []struct {
		name, top, item, wantUsage string
		fail                       bool
	}{
		{"failed", `"status":"failed",`, "", "", true},
		{"failed item", `"status":"completed",`, `"status":" FAILED ",`, "", true},
		{"cancelled", "", `"status":"cancelled",`, "", true},
		{"top error", `"error":{"message":"private"},`, "", "", true},
		{"item error", `"error":null,`, `"error":"private",`, "", true},
		{"bad status", `"status":{"detail":"private"},`, "", "", true},
		{"duplicate failure", `"status":"failed","status":"completed",`, "", "", true},
		{"duplicate error", "", `"error":{"message":"private"},"error":null,`, "", true},
		{"success", `"status":"completed","error":null,`, `"status":"success","error":null,`, "", false},
		{"malformed usage", `"usage":{"total_tokens":"private","input_tokens":2},`, "", "", false},
		{"scalar", `"usage":"private",`, "", "", false},
		{"duplicate core first invalid", `"usage":{"total_tokens":"bad","total_tokens":0},`, "", "", false},
		{"duplicate core last invalid", `"usage":{"total_tokens":0,"total_tokens":"bad"},`, "", "", false},
		{"duplicate usage first invalid", `"usage":false,"usage":{"total_tokens":0},`, "", "", false},
		{"duplicate usage last invalid", `"usage":{"total_tokens":0},"usage":null,`, "", "", false},
		{"zero", `"usage":{"total_tokens":0,"private":"hidden"},`, "", `{"total_tokens":0}`, false},
		{"partial", `"usage":{"output_tokens":4},`, "", `{"output_tokens":4}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				_, _ = io.WriteString(w, "{"+tc.top+`"data":[{`+tc.item+`"b64_json":"`+b64+`"}]}`)
			}))
			defer srv.Close()
			dir := t.TempDir()
			g, err := NewImagesAPI(srv.URL, "fixture", config.ImageOptions{Model: "test"}, dir, "", 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			got, err := g.Generate(t.Context(), GenerateRequest{Prompt: "fixture"})
			files, readErr := os.ReadDir(dir)
			if readErr != nil || calls.Load() != 1 {
				t.Fatal("unexpected request count or unreadable directory")
			}
			if tc.fail {
				if !errors.Is(err, ErrImagesAPI) || Retryable(err) || strings.Contains(err.Error(), "private") || got != (GenerateResult{}) || len(files) != 0 {
					t.Fatal("failure was published, retryable, or leaked upstream information")
				}
				return
			}
			data, readErr := os.ReadFile(got.Path)
			if err != nil || readErr != nil || len(files) != 1 || !bytes.Equal(data, image) {
				t.Fatal("missing or changed image")
			}
			if tc.wantUsage == "" {
				if got.Usage != nil {
					t.Fatal("fabricated usage")
				}
			} else if encoded, err := json.Marshal(got.Usage); err != nil || string(encoded) != tc.wantUsage {
				t.Fatal("wrong counters")
			}
		})
	}
}

func TestImagesAPIRejectsDuplicateImageFields(t *testing.T) {
	field := `"b64_json":"` + base64.StdEncoding.EncodeToString(samplePNG(t)) + `"`
	data := `"data":[{` + field + `}]`
	for name, fields := range map[string]string{
		"empty object":      data + `,"data":[{}]`,
		"null element":      data + `,"data":[null]`,
		"case alias":        data + `,"DATA":[null]`,
		"same image":        data + "," + data,
		"null first":        `"data":null,` + data,
		"null payload":      `"data":[{` + field + `,"b64_json":null}]`,
		"payload alias":     `"data":[{"B64_JSON":null,` + field + `}]`,
		"multiple payloads": `"data":[{"b64_json":"private",` + field + `}]`,
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				_, _ = io.WriteString(w, `{"usage":{"total_tokens":9},`+fields+`}`)
			}))
			defer srv.Close()
			dir := t.TempDir()
			g, err := NewImagesAPI(srv.URL, "fixture", config.ImageOptions{Model: "test"}, dir, "", 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			got, err := g.Generate(t.Context(), GenerateRequest{Prompt: "fixture"})
			entries, listErr := os.ReadDir(dir)
			if !errors.Is(err, ErrImagesAPI) || Retryable(err) || strings.Contains(err.Error(), "private") ||
				got != (GenerateResult{}) || calls.Load() != 1 || listErr != nil || len(entries) != 0 {
				t.Fatal("ambiguous image accepted, retried or leaked")
			}
		})
	}
}
