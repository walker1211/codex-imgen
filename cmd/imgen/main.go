package main

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	api "github.com/walker1211/codex-imgen/internal/api"
	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/cli"
	"github.com/walker1211/codex-imgen/internal/config"
	"github.com/walker1211/codex-imgen/internal/doctor"
	"github.com/walker1211/codex-imgen/internal/logutil"
	"github.com/walker1211/codex-imgen/internal/notify"
	"github.com/walker1211/codex-imgen/internal/result"
	"github.com/walker1211/codex-imgen/internal/scheduler"
	"github.com/walker1211/codex-imgen/internal/service"
	"github.com/walker1211/codex-imgen/internal/store"
)

func main() {
	ctx := context.Background()
	cmd, parseErr := cli.ParseCommand(os.Args[1:])
	app := cli.App{Stdout: os.Stdout, Stderr: os.Stderr}
	if parseErr != nil {
		os.Exit(app.Run(ctx, os.Args[1:]))
	}
	home, err := os.UserHomeDir()
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "home directory unavailable")
		os.Exit(1)
	}
	cfg, err := config.Load(config.DefaultPath())
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "configuration loading failed")
		os.Exit(1)
	}
	if cfg.Server.Listen == "" {
		cfg.Server.Listen = "127.0.0.1:18080"
	}

	var generator backend.Generator
	if cmd.Name == "run" || cmd.Name == "serve" {
		generator, err = makeGenerator(home, &cfg, cmd)
		if err != nil {
			if cmd.JSON {
				_, _ = fmt.Fprint(os.Stdout, result.RenderJSON(result.Result{Error: err.Error()}))
				os.Exit(1)
			}
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}

	switch cmd.Name {
	case "run":
		app.Engine = cli.LocalEngine{PreservePaidResults: cfg.Backend.Type != "built_in_codex", Generator: generator, Prefix: cfg.Backend.Prompt.Prefix, Prelude: cfg.Backend.Prompt.Prelude, MaxAttempts: cfg.Scheduler.MaxAttempts}
	case "serve":
		dataDir, dbPath := storagePaths(home, cfg)
		st, err := store.OpenService(dbPath)
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "service database unavailable or already in use")
			os.Exit(1)
		}
		defer st.Close()
		hub := notify.NewWebSocketHub()
		serveGen := serveGenerator(generator, cfg)
		svc := &service.Service{Store: st, Generator: serveGen, PromptPrefix: cfg.Backend.Prompt.Prefix, PromptPrelude: cfg.Backend.Prompt.Prelude, DefaultJobConcurrency: cfg.Scheduler.DefaultJobConcurrency, MaxJobConcurrency: cfg.Scheduler.MaxJobConcurrency, MaxCountPerJob: cfg.Scheduler.MaxCountPerJob, ImageInputDir: imageInputDir(dataDir, cfg), MaxAttempts: cfg.Scheduler.MaxAttempts, Publisher: hub}
		handler := api.NewServerWithOptions(svc, api.ServerOptions{
			Notifier: hub,
			Realtime: realtimeOptions(serveGen, cfg),
		})
		if cfg.Backend.Type != "built_in_codex" {
			handler = localImagesHandler(handler, os.Getenv("IMGEN_SERVICE_TOKEN"))
		}
		server := &http.Server{Addr: cfg.Server.Listen, Handler: handler, ReadTimeout: cfg.Server.ReadTimeout, WriteTimeout: cfg.Server.WriteTimeout}
		logutil.Println("service starting")
		if err := notify.ValidateEmailConfig(cfg.Email); err != nil {
			_, _ = os.Stderr.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
		maintenance := scheduler.Maintenance{Store: st, Active: svc.Active, Mailer: notify.NewMailer(cfg.Email), LeaseTimeout: cfg.Scheduler.TaskLeaseTimeout}
		app.ServerRunner = cli.HTTPServerRunner{
			Server: server,
			OnStart: func() error {
				if err := st.PrepareService(ctx, cmd.AdoptLegacyJobs); err != nil {
					if err == store.ErrLegacyJobs {
						return err
					}
					return fmt.Errorf("service database preparation failed")
				}
				var recoveryErr error
				if cfg.Scheduler.MaintenanceInterval <= 0 {
					// No future sweep will close unfinished jobs.
					recoveryErr = st.ReconcileInterruptedJobs(ctx, time.Now(), 0, svc.Active)
				} else {
					recoveryErr = maintenance.Reconcile(ctx)
				}
				if recoveryErr != nil {
					return fmt.Errorf("service job recovery failed")
				}
				return nil
			},
			Maintenance:         cli.MaintenanceAdapter{Maintenance: maintenance},
			MaintenanceInterval: cfg.Scheduler.MaintenanceInterval,
		}
	case "submit", "status", "get", "list", "cancel":
		dataDir, _ := storagePaths(home, cfg)
		token := os.Getenv("IMGEN_SERVICE_TOKEN")
		if token != "" && (!isLocalListener(cfg.Server.Listen) || !validServiceToken(token)) {
			_, _ = fmt.Fprintln(os.Stderr, "local service token must be independent and used on loopback")
			os.Exit(1)
		}
		app.Client = &cli.Client{ServiceAuth: token, BaseURL: "http://" + cfg.Server.Listen, ImageInputDir: imageInputDir(dataDir, cfg)}
	case "doctor":
		app.OpenClawDoctor = doctor.NewOpenClawChecker(home)
	}

	os.Exit(app.Run(ctx, os.Args[1:]))
}

// Require a separate token for paid routes. Refuse cross-origin browser
// requests (including WebSocket handshakes) and untrusted Host values.
func localImagesHandler(next http.Handler, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		origin := r.Header.Get("Origin")
		if err != nil || (host != "localhost" && !net.ParseIP(host).IsLoopback()) || (origin != "" && origin != "http://"+r.Host) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isLocalListener(addr string) bool {
	target, err := netip.ParseAddrPort(addr)
	return err == nil && target.Addr().IsLoopback() && target.Addr().Zone() == ""
}

func validServiceToken(token string) bool {
	return len(token) >= 24 && !strings.ContainsAny(token, " \n\r\t") &&
		token != strings.TrimSpace(os.Getenv("IMGEN_OPENAI_API_KEY")) &&
		token != strings.TrimSpace(os.Getenv("IMGEN_RELAY_API_KEY"))
}

func makeGenerator(home string, cfg *config.Config, cmd cli.Command) (backend.Generator, error) {
	b := &cfg.Backend
	if cmd.Backend != "" {
		b.Type = cmd.Backend
	}
	var opts config.ImageOptions
	var base, key string
	switch b.Type {
	case "built_in_codex":
		if cmd.ImageModel != "" || cmd.Quality != "" || cmd.Size != "" || cmd.Mask != "" {
			return nil, fmt.Errorf("image flags require --backend openai or relay")
		}
		return backend.BuiltinCodex{
			Command:                cfg.Backend.Command,
			Model:                  cfg.Backend.Model,
			ReasoningEffort:        cfg.Backend.ReasoningEffort,
			CWD:                    cfg.Backend.CWD,
			Timeout:                cfg.Backend.Timeout,
			DeliveryDir:            cfg.Backend.DeliveryDir,
			DeliveryMaxFiles:       cfg.Backend.DeliveryMaxFiles,
			CleanupSourceThreadDir: cfg.Backend.CleanupSourceThreadDir,
			CodexHome:              filepath.Join(home, ".codex"),
		}, nil
	case "openai":
		opts, base, key = b.OpenAI, "https://api.openai.com/v1", os.Getenv("IMGEN_OPENAI_API_KEY")
	case "relay":
		opts, base, key = b.Relay, os.Getenv("IMGEN_RELAY_BASE_URL"), os.Getenv("IMGEN_RELAY_API_KEY")
	default:
		return nil, fmt.Errorf("unknown image backend")
	}
	if cmd.ImageModel != "" {
		opts.Model = cmd.ImageModel
	}
	if cmd.Quality != "" {
		opts.Quality = cmd.Quality
	}
	if cmd.Size != "" {
		opts.Size = cmd.Size
	}
	dataDir, _ := storagePaths(home, *cfg)
	dir := b.DeliveryDir
	if dir == "" {
		dir = filepath.Join(dataDir, "images")
	}
	inputDir := ""
	if cmd.Name == "serve" {
		if !isLocalListener(cfg.Server.Listen) {
			return nil, fmt.Errorf("Images API service requires a loopback listener")
		}
		token := os.Getenv("IMGEN_SERVICE_TOKEN")
		if !validServiceToken(token) {
			return nil, fmt.Errorf("API-backed serve requires a separate IMGEN_SERVICE_TOKEN (at least 24 characters)")
		}
		inputDir = imageInputDir(dataDir, *cfg)
	}
	// Never send Codex instructions to Images or replay a possibly billed request.
	b.Prompt = config.PromptConfig{}
	cfg.Scheduler.MaxAttempts = 1
	return backend.NewImagesAPI(base, key, opts, dir, inputDir, b.Timeout)
}

func serveGenerator(generator backend.Generator, cfg config.Config) backend.Generator {
	return backend.NewQueuedGenerator(generator, cfg.Scheduler.GlobalMaxConcurrency)
}

func realtimeOptions(generator backend.Generator, cfg config.Config) api.RealtimeOptions {
	return api.RealtimeOptions{
		Enabled:            cfg.Realtime.Enabled,
		Generator:          generator,
		PromptPrefix:       cfg.Backend.Prompt.Prefix,
		PromptPrelude:      cfg.Backend.Prompt.Prelude,
		DefaultItemTimeout: cfg.Realtime.ItemTimeout,
		MaxItemTimeout:     cfg.Realtime.MaxItemTimeout,
		MaxSessions:        cfg.Realtime.MaxSessions,
		MaxItemsPerSession: cfg.Realtime.MaxItemsPerSession,
		MaxCountPerItem:    cfg.Realtime.MaxCountPerItem,
	}
}

func storagePaths(home string, cfg config.Config) (string, string) {
	dataDir := cfg.Storage.DataDir
	if dataDir == "" {
		dataDir = filepath.Join(home, ".local", "share", "codex-imgen")
	}
	dbPath := cfg.Storage.SQLitePath
	if dbPath == "" {
		dbPath = filepath.Join(dataDir, "imgen.db")
	}
	return dataDir, dbPath
}

func imageInputDir(dataDir string, cfg config.Config) string {
	if cfg.Storage.ImageInputDir != "" {
		return cfg.Storage.ImageInputDir
	}
	return filepath.Join(dataDir, "input_images")
}
