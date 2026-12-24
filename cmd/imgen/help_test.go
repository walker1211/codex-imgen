package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/walker1211/codex-imgen/internal/cli"
)

func TestHelpBeforeConfig(t *testing.T) {
	// Exercise main's option dispatch and os.Exit in an isolated subprocess.
	if os.Getenv("IMGEN_TEST_HELP_CHILD") == "1" {
		os.Args = []string{"imgen", "help"}
		main()
		return
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "configs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "configs", "config.yaml"), []byte("broken: ["), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestHelpBeforeConfig$")
	cmd.Dir = dir
	cmd.Env = []string{"IMGEN_TEST_HELP_CHILD=1", "HOME=" + dir, "USERPROFILE=" + dir}
	if out, err := cmd.Output(); err != nil || string(out) != cli.UsageText() {
		t.Fatal("help must work without a usable configuration")
	}
}
