package backend

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/walker1211/codex-imgen/internal/codex"
	"github.com/walker1211/codex-imgen/internal/parser"
)

func TestCodexFileURI(t *testing.T) {
	raw := samplePNG(t)
	for _, mode := range []string{"saved_and_thread", "thread_only", "recovery", "wrong_thread", "wrong_file"} {
		t.Run(mode, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "目录 A")
			b := BuiltinCodex{CodexHome: home, CleanupSourceThreadDir: true}
			if mode != "recovery" {
				b.DeliveryDir = filepath.Join(t.TempDir(), "交付 A")
			}
			var source string
			b.Runner = commandRunnerFunc(func(context.Context, codex.Request) (codex.RunResult, error) {
				source = writeSourceImage(t, home, "current", "图 #100%.png", string(raw))
				out := codex.RunResult{Stdout: `{"type":"thread.started","thread_id":"current"}` + "\r\n"}
				saved := source
				switch mode {
				case "thread_only":
					return out, nil
				case "recovery":
					return out, context.DeadlineExceeded
				case "wrong_thread":
					saved = filepath.Join(home, "generated_images", "another", filepath.Base(source))
				case "wrong_file":
					saved = filepath.Join(filepath.Dir(source), "another.png")
				}
				out.Stdout += "Saved to: " + parser.FileURI(saved) + "\r\n"
				return out, nil
			})
			got, err := b.Generate(t.Context(), GenerateRequest{})
			if mode == "wrong_thread" || mode == "wrong_file" {
				if err == nil || Retryable(err) || got.Path != "" || !matchesFile(source, raw) {
					t.Fatal("inconsistent Saved to accepted, retryable or removed")
				}
				return
			}
			parsed, parseErr := parser.ExtractImageResult("Saved to: "+got.URI, "")
			if err != nil || parseErr != nil || parsed.Path != got.Path || !matchesFile(got.Path, raw) ||
				!strings.HasPrefix(got.URI, "file:///") || strings.Contains(got.URI, "%5C") || !strings.Contains(got.URI, "%20") {
				t.Fatal("missing image or invalid returned URI")
			}
			if mode == "recovery" {
				if got.Path != source {
					t.Fatal("expected the recovered source")
				}
			} else if _, err := os.Stat(source); !os.IsNotExist(err) {
				t.Fatal("verified source still present after delivery")
			}
		})
	}
}
