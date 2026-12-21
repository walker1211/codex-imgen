package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/cli"
	"github.com/walker1211/codex-imgen/internal/config"
)

func TestGeneratorSelectionKeepsCodexAndIsolatesAPIProfiles(t *testing.T) {
	t.Setenv("IMGEN_SERVICE_TOKEN", "test-local-credential-for-service")
	cfg := config.Default()
	cfg.Backend.Model = "agent"
	cfg.Backend.ReasoningEffort = "high"
	cfg.Backend.Prompt.Prelude = "Codex only"
	home := t.TempDir()
	t.Setenv("IMGEN_OPENAI_API_KEY", "only-official")
	t.Setenv("IMGEN_RELAY_API_KEY", "")
	t.Setenv("IMGEN_RELAY_BASE_URL", "")
	gen, err := makeGenerator(home, &cfg, cli.Command{Name: "run"})
	if err != nil {
		t.Fatal(err)
	}
	old, ok := gen.(backend.BuiltinCodex)
	if !ok || old.Model != "agent" || old.ReasoningEffort != "high" || cfg.Scheduler.MaxAttempts != 3 || cfg.Backend.Prompt.Prefix != "$imagegen" {
		t.Fatal("changed default backend")
	}
	if _, err = makeGenerator(home, &cfg, cli.Command{Name: "run", Quality: "high"}); err == nil {
		t.Fatal("ignored API option in Codex mode")
	}
	if _, err = makeGenerator(home, &cfg, cli.Command{Name: "run", Backend: "relay"}); err == nil {
		t.Fatal("relay fell back to official")
	}
	if _, err = makeGenerator(home, &cfg, cli.Command{Name: "serve", Backend: "openai"}); err != nil {
		t.Fatal(err)
	}
	if cfg.Scheduler.MaxAttempts != 1 || cfg.Backend.Prompt != (config.PromptConfig{}) {
		t.Fatal("inherited Codex retries or prompt")
	}
	t.Setenv("IMGEN_OPENAI_API_KEY", "")
	t.Setenv("IMGEN_RELAY_API_KEY", "only-relay")
	if _, err = makeGenerator(home, &cfg, cli.Command{Name: "run", Backend: "openai"}); err == nil {
		t.Fatal("official fell back to relay")
	}
	cfg.Server.Listen = ":8080"
	if _, err = makeGenerator(home, &cfg, cli.Command{Name: "serve", Backend: "relay"}); err == nil {
		t.Fatal("unsafe service bind")
	}
}

func TestRelayFlagsAndBillableFailureNotReplayed(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var b map[string]any
		if json.NewDecoder(r.Body).Decode(&b) != nil || b["model"] != "image-vendor" || b["quality"] != "high" || b["size"] != "1024x1024" || b["prompt"] != "boat" || r.Header.Get("Authorization") != "Bearer test-relay" {
			t.Error("wrong options, prompt or credentials")
		}
		http.Error(w, "private", 503)
	}))
	defer srv.Close()
	t.Setenv("IMGEN_SERVICE_TOKEN", "test-local-credential-for-service")
	t.Setenv("IMGEN_RELAY_API_KEY", "test-relay")
	t.Setenv("IMGEN_RELAY_BASE_URL", srv.URL+"/v1/")
	t.Setenv("IMGEN_OPENAI_API_KEY", "test-official")
	for _, mode := range []string{"run", "serve"} {
		args := []string{"--backend", "relay", "--image-model", "image-vendor", "--quality", "high", "--size", "1024x1024"}
		if mode == "serve" {
			args = append([]string{"serve"}, args...)
		} else {
			args = append(args, "boat")
		}
		cmd, err := cli.ParseCommand(args)
		if err != nil {
			t.Fatal(err)
		}
		cfg := config.Default()
		cfg.Backend.Prompt.Prelude = "Codex only"
		gen, err := makeGenerator(t.TempDir(), &cfg, cmd)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Scheduler.MaxAttempts != 1 {
			t.Fatal("unsafe retry count")
		}
		engine := cli.LocalEngine{Generator: gen, Prefix: cfg.Backend.Prompt.Prefix, Prelude: cfg.Backend.Prompt.Prelude, MaxAttempts: cfg.Scheduler.MaxAttempts}
		_, err = engine.RunSync(context.Background(), cli.SyncRequest{Prompt: "boat"})
		if err == nil || !strings.Contains(err.Error(), "503") || strings.Contains(err.Error(), "private") {
			t.Fatal("bad HTTP error")
		}
	}
	if calls.Load() != 2 {
		t.Fatal("billable POST replayed")
	}
}

func TestPaidServiceRejectsUntrustedBrowserRequests(t *testing.T) {
	h := localImagesHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }), "test-credential")
	for _, tc := range []struct {
		host, origin string
		want         int
	}{
		{"127.0.0.1:8989", "", 204}, {"localhost:8989", "http://localhost:8989", 204}, {"other.invalid:8989", "", 403}, {"localhost:8989", "https://other.invalid", 403},
	} {
		r := httptest.NewRequest("GET", "/v1/realtime/generate/ws", nil)
		r.Header.Set("Authorization", "Bearer test-credential")
		r.Host = tc.host
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("status %d, want %d", w.Code, tc.want)
		}
	}
}

func TestPaidServiceRequiresIndependentCredential(t *testing.T) {
	t.Setenv("IMGEN_OPENAI_API_KEY", "test-official-key-that-is-long-enough")
	cfg := config.Default()
	for _, token := range []string{"", "short", "test-official-key-that-is-long-enough"} {
		t.Setenv("IMGEN_SERVICE_TOKEN", token)
		if _, err := makeGenerator(t.TempDir(), &cfg, cli.Command{Name: "serve", Backend: "openai"}); err == nil {
			t.Fatal("missing or shared credential accepted")
		}
	}
	h := localImagesHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unauthorized request reached upstream") }), "local-test-credential")
	for _, path := range []string{"/v1/jobs", "/v1/realtime/generate/ws"} {
		for _, auth := range []string{"", "Bearer invalid"} {
			req := httptest.NewRequest("GET", path, nil)
			req.Host = "localhost:8989"
			req.Header.Set("Authorization", auth)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != 401 {
				t.Fatalf("unexpected status %d", w.Code)
			}
		}
	}
}

func TestLocalCredentialsCannotReuseProviderKeys(t *testing.T) {
	const token = "test-long-credential-for-client-checks"
	for _, key := range []string{"IMGEN_RELAY_API_KEY", "IMGEN_OPENAI_API_KEY"} {
		t.Setenv("IMGEN_RELAY_API_KEY", "")
		t.Setenv("IMGEN_OPENAI_API_KEY", "")
		t.Setenv(key, " "+token+" ")
		if validServiceToken(token) {
			t.Fatal("service token equals provider key")
		}
	}
	if isLocalListener("127.0.0.1:8080@other.invalid") || !isLocalListener("[::1]:8080") {
		t.Fatal("local endpoint check failed")
	}
}

type maskTransport func(*http.Request) (*http.Response, error)

func (f maskTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMaskedEditProfiles(t *testing.T) {
	dir := t.TempDir()
	input := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	input.SetNRGBA(1, 0, color.NRGBA{R: 200, A: 255})
	mask := image.NewNRGBA(input.Bounds())
	mask.SetNRGBA(1, 0, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
	paths := map[string]string{}
	data := map[string][]byte{}
	for name, img := range map[string]image.Image{"image": input, "mask": mask} {
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		paths[name] = filepath.Join(dir, "private-"+name+".png")
		data[name] = buf.Bytes()
		if err := os.WriteFile(paths[name], data[name], 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("IMGEN_OPENAI_API_KEY", "test-openai")
	t.Setenv("IMGEN_RELAY_API_KEY", "test-relay")
	t.Setenv("IMGEN_RELAY_BASE_URL", "https://relay.invalid")
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	for _, provider := range []string{"built_in_codex", "openai", "relay"} {
		t.Run(provider, func(t *testing.T) {
			args := []string{"--backend", provider, "--image", paths["image"], "--mask", paths["mask"]}
			if provider != "built_in_codex" {
				args = append(args, "--quality", "high")
			}
			args = append(args, "--json", "fill the gap")
			cmd, err := cli.ParseCommand(args)
			if err != nil {
				t.Fatal(err)
			}
			cfg := config.Default()
			cfg.Backend.DeliveryDir = dir
			gen, err := makeGenerator(dir, &cfg, cmd)
			if provider == "built_in_codex" {
				if err == nil {
					t.Fatal("default backend silently ignored mask")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			http.DefaultTransport = maskTransport(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				defer r.Body.Close()
				host := "api.openai.com"
				if provider == "relay" {
					host = "relay.invalid"
				}
				if r.URL.Host != host || r.URL.Path != "/v1/images/edits" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test-"+provider {
					t.Error("wrong edit route")
				}
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					return nil, err
				}
				defer r.MultipartForm.RemoveAll()
				if len(r.MultipartForm.File) != 2 || r.FormValue("quality") != "high" || r.FormValue("prompt") != "fill the gap" {
					t.Error("wrong edit fields")
				}
				for key, expected := range data {
					parts := r.MultipartForm.File[key]
					if len(parts) != 1 || strings.Contains(parts[0].Filename, "private") || parts[0].Header.Get("Content-Type") != "image/png" {
						t.Errorf("wrong %s part", key)
						continue
					}
					part, err := parts[0].Open()
					if err != nil {
						return nil, err
					}
					got, err := io.ReadAll(part)
					part.Close()
					if err != nil || !bytes.Equal(got, expected) {
						t.Errorf("incorrect %s content", key)
					}
				}
				body := "{\"data\":[{\"b64_json\":\"" + base64.StdEncoding.EncodeToString(data["image"]) + "\"}]}"
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			var stdout bytes.Buffer
			app := cli.App{Stdout: &stdout, Stderr: io.Discard, Engine: cli.LocalEngine{Generator: gen, MaxAttempts: cfg.Scheduler.MaxAttempts}}
			if code := app.Run(context.Background(), args); code != 0 || calls.Load() != 1 || !strings.Contains(stdout.String(), ".png") {
				t.Fatal("masked edit failed or replayed")
			}
		})
	}
}
