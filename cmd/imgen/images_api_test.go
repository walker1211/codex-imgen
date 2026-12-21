package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
