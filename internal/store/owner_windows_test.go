package store

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsDatabaseLockAcrossProcesses(t *testing.T) {
	const child = "IMGEN_TEST_DATABASE_LOCK_CHILD"
	if os.Getenv(child) == "1" {
		if _, err := os.Stat("alias.db"); err != nil {
			t.Fatal("missing test database alias")
		}
		f, err := claimDatabase("alias.db")
		if err == nil {
			_ = f.Close()
			t.Fatal("second process acquired the database lock")
		}
		if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			t.Fatalf("expected a byte-range lock conflict, got %v", err)
		}
		return
	}

	dir := t.TempDir()
	path, alias := filepath.Join(dir, "jobs.db"), filepath.Join(dir, "alias.db")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, alias); err != nil {
		t.Fatal(err)
	}
	owner, err := claimDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = owner.Close() })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.v", "-test.run=^"+t.Name()+"$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), child+"=1")
	if output, err := cmd.CombinedOutput(); err != nil || !bytes.Contains(output, []byte("--- PASS: "+t.Name())) {
		t.Fatalf("lock probe failed: %v\n%s", err, output)
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := claimDatabase(alias)
	if err != nil {
		t.Fatal("released database could not be reclaimed through its hard link")
	}
	_ = next.Close()
}
