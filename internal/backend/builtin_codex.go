package backend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/walker1211/codex-imgen/internal/codex"
	"github.com/walker1211/codex-imgen/internal/parser"
)

type CommandRunner interface {
	Run(context.Context, codex.Request) (codex.RunResult, error)
}

type BuiltinCodex struct {
	Command                string
	Model                  string
	ReasoningEffort        string
	CWD                    string
	Timeout                time.Duration
	DeliveryDir            string
	DeliveryMaxFiles       int
	CleanupSourceThreadDir bool
	CodexHome              string
	Runner                 CommandRunner
}

func (b BuiltinCodex) Generate(ctx context.Context, req GenerateRequest) (GenerateResult, error) {
	args := []string{"exec", "--json"}
	if b.ReasoningEffort != "" {
		args = append(args, "--config", "model_reasoning_effort="+strconv.Quote(b.ReasoningEffort))
	}
	model := req.Model
	if model == "" {
		model = b.Model
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	cwd := req.CWD
	if cwd == "" {
		cwd = b.CWD
	}
	if cwd != "" {
		args = append(args, "--cd", cwd)
	}
	for _, image := range req.Images {
		args = append(args, "--image", image)
	}
	args = append(args, "--", req.Prompt)

	runner := b.Runner
	if runner == nil {
		runner = codex.Runner{}
	}
	started := time.Now()
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	result, err := runner.Run(runCtx, codex.Request{
		CheckImage: func(threadID string) bool {
			// Give Codex time to finish its normal response and usage reporting.
			if _, ok := completedPNG(b.codexHome(), threadID, started, 3*time.Second); !ok {
				return false
			}
			stop()
			return true
		},
		Command:     b.command(),
		Args:        args,
		Env:         codexEnvironment(),
		Timeout:     b.timeout(),
		CodexHome:   b.codexHome(),
		RecordPhase: codex.PhaseRecorder(req.RecordPhase),
	})
	if ctx.Err() == context.Canceled {
		return GenerateResult{}, ctx.Err()
	}
	var parsed parser.ImageResult
	var recovered recoveredPNG
	if runCtx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
		// Recheck after the process has stopped, including files completed just before timeout.
		var ok bool
		recovered, ok = completedPNG(b.codexHome(), parser.ThreadID(result.Stdout), started, 0)
		if !ok {
			if errors.Is(err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded {
				return GenerateResult{}, fmt.Errorf("codex exec: %w; check generated images before retrying", context.DeadlineExceeded)
			}
			return GenerateResult{}, fmt.Errorf("%w: image changed before delivery", ErrNoRetry)
		}
		parsed = recovered.ImageResult
		if req.RecordPhase != nil {
			req.RecordPhase("image.recovered", time.Now(), "")
		}
		if b.DeliveryDir == "" && !recovered.unchanged() {
			return GenerateResult{}, fmt.Errorf("%w: source image changed", ErrNoRetry)
		}
	} else if err != nil {
		if _, ok := completedPNG(b.codexHome(), parser.ThreadID(result.Stdout), started, 0); ok {
			return GenerateResult{}, fmt.Errorf("%w: codex failed after saving an image", ErrNoRetry)
		}
		return GenerateResult{}, fmt.Errorf("codex exec failed: %s", formatCommandError(err, result))
	} else {
		if req.RecordPhase != nil {
			req.RecordPhase("parser.started", time.Now(), "")
		}
		parsed, err = parser.ExtractImageResult(result.Stdout, b.codexHome())
		if err != nil {
			if req.RecordPhase != nil {
				req.RecordPhase("parser.failed", time.Now(), "error_len="+strconv.Itoa(len(err.Error())))
			}
			return GenerateResult{}, err
		}
		if req.RecordPhase != nil {
			req.RecordPhase("parser.completed", time.Now(), "path_len="+strconv.Itoa(len(parsed.Path)))
		}
	}
	if ctx.Err() == context.Canceled {
		return GenerateResult{}, ctx.Err()
	}
	path := parsed.Path
	uri := parsed.URI
	if b.DeliveryDir != "" {
		if recovered.data != nil {
			path, err = writeDeliveryImage(parsed.Path, b.DeliveryDir, recovered.data)
		} else {
			path, err = copyImageToDeliveryDir(parsed.Path, b.DeliveryDir)
		}
		if err != nil {
			return GenerateResult{}, fmt.Errorf("%w: %w", ErrNoRetry, err)
		}
		if err := pruneDeliveryDir(b.DeliveryDir, b.DeliveryMaxFiles); err != nil {
			return GenerateResult{}, fmt.Errorf("%w: %w", ErrNoRetry, err)
		}
		if b.CleanupSourceThreadDir {
			if recovered.data != nil {
				err = recovered.cleanup()
			} else {
				err = cleanupSourceThreadDir(parsed.Path, b.codexHome())
			}
			if err != nil {
				return GenerateResult{}, fmt.Errorf("%w: %w", ErrNoRetry, err)
			}
		}
		uri = (&url.URL{Scheme: "file", Path: path}).String()
	}
	return GenerateResult{Path: path, URI: uri, RawOutput: result.Stdout + result.Stderr}, nil
}

func codexEnvironment() []string {
	env := os.Environ()
	out := env[:0]
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(name) {
		case "IMGEN_OPENAI_API_KEY", "IMGEN_RELAY_API_KEY", "IMGEN_RELAY_BASE_URL", "IMGEN_SERVICE_TOKEN":
			continue
		}
		out = append(out, entry)
	}
	return out
}

func copyImageToDeliveryDir(sourcePath string, deliveryDir string) (string, error) {
	content, err := os.ReadFile(sourcePath)
	if err != nil {
		return "", err
	}
	return writeDeliveryImage(sourcePath, deliveryDir, content)
}

func writeDeliveryImage(sourcePath, deliveryDir string, content []byte) (string, error) {
	if err := os.MkdirAll(deliveryDir, 0755); err != nil {
		return "", err
	}
	targetPath := filepath.Join(deliveryDir, deliveryFileName(sourcePath))
	if err := os.WriteFile(targetPath, content, 0o644); err != nil {
		return "", err
	}
	return targetPath, nil
}

func deliveryFileName(sourcePath string) string {
	cleanPath := filepath.Clean(sourcePath)
	base := filepath.Base(cleanPath)
	parent := filepath.Base(filepath.Dir(cleanPath))
	sum := sha256.Sum256([]byte(cleanPath))
	hash := hex.EncodeToString(sum[:4])
	if parent == "" || parent == "." || parent == string(filepath.Separator) {
		return hash + "-" + base
	}
	return parent + "-" + hash + "-" + base
}

func cleanupSourceThreadDir(sourcePath string, codexHome string) error {
	generatedImagesDir, err := filepath.Abs(filepath.Join(codexHome, "generated_images"))
	if err != nil {
		return err
	}
	source, err := filepath.Abs(sourcePath)
	if err != nil {
		return err
	}
	threadDir := filepath.Clean(filepath.Dir(source))
	if threadDir == generatedImagesDir || filepath.Dir(threadDir) != generatedImagesDir {
		return nil
	}
	rel, err := filepath.Rel(generatedImagesDir, threadDir)
	if err != nil || rel == "." || rel == ".." || strings.Contains(rel, string(filepath.Separator)) {
		return nil
	}
	if strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil
	}
	return os.RemoveAll(threadDir)
}

func pruneDeliveryDir(deliveryDir string, maxFiles int) error {
	if maxFiles <= 0 {
		return nil
	}
	entries, err := os.ReadDir(deliveryDir)
	if err != nil {
		return err
	}
	type deliveryFile struct {
		path    string
		name    string
		modTime time.Time
	}
	files := make([]deliveryFile, 0, len(entries))
	for _, entry := range entries {
		// A shared delivery directory can contain paid results or in-flight API writes.
		if (strings.HasPrefix(entry.Name(), ".imgen-") && strings.HasSuffix(entry.Name(), ".part")) ||
			(strings.HasPrefix(entry.Name(), "imgen-") && strings.HasSuffix(entry.Name(), ".png")) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		files = append(files, deliveryFile{
			path:    filepath.Join(deliveryDir, entry.Name()),
			name:    entry.Name(),
			modTime: info.ModTime(),
		})
	}
	if len(files) <= maxFiles {
		return nil
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].modTime.Equal(files[j].modTime) {
			return files[i].name > files[j].name
		}
		return files[i].modTime.After(files[j].modTime)
	})
	for _, file := range files[maxFiles:] {
		if err := os.Remove(file.path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (b BuiltinCodex) command() string {
	if b.Command != "" {
		return b.Command
	}
	return "codex"
}

func (b BuiltinCodex) codexHome() string {
	if b.CodexHome != "" {
		return b.CodexHome
	}
	home, _ := os.UserHomeDir()
	return home + "/.codex"
}

func (b BuiltinCodex) timeout() time.Duration {
	if b.Timeout > 0 {
		return b.Timeout
	}
	return 90 * time.Second
}

func formatCommandError(err error, result codex.RunResult) string {
	parts := []string{"execution failed"}
	if err == context.DeadlineExceeded {
		parts = append(parts, "deadline exceeded")
	} else if err != nil {
		parts = append(parts, err.Error())
	}
	if result.ExitCode != 0 {
		parts = append(parts, fmt.Sprintf("exit_code=%d", result.ExitCode))
	}
	stderr := summarizeOutput(result.Stderr)
	if stderr != "" {
		parts = append(parts, fmt.Sprintf("stderr: %s", stderr))
	}
	stdout := summarizeOutput(result.Stdout)
	if stdout != "" {
		parts = append(parts, fmt.Sprintf("stdout: %s", stdout))
	}
	return strings.Join(parts, "; ")
}

func summarizeOutput(output string) string {
	output = strings.TrimSpace(output)
	if output == "" {
		return ""
	}
	output = strings.ReplaceAll(output, "\n", " | ")
	if len(output) <= 200 {
		return output
	}
	return output[:200] + "..."
}
