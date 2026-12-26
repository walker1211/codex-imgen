package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cleanupFixture(t *testing.T) (*os.Root, *os.File, os.FileInfo, string) {
	t.Helper()
	dir, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dir.Close() })
	f, err := dir.OpenFile("ig.png", os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	_, digest, err := CopySnapshot(f, strings.NewReader("original"))
	if err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	return dir, f, info, digest
}

// Windows can finalize the last write time when the writer closes.
func closedCleanupFixture(t *testing.T) (*os.Root, os.FileInfo, string) {
	t.Helper()
	dir, f, initial, digest := cleanupFixture(t)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := dir.Lstat(initial.Name())
	if err != nil || !os.SameFile(initial, info) {
		t.Fatal("fixture changed identity on close")
	}
	return dir, info, digest
}

func TestCleanupOnlyVerifiedFile(t *testing.T) {
	dir, info, digest := closedCleanupFixture(t)
	if err := RemoveVerified(dir, info, strings.Repeat("0", 64), nil); err != nil {
		t.Fatal(err)
	}
	if b, err := dir.ReadFile(info.Name()); err != nil || string(b) != "original" {
		t.Fatal("cleaned a digest mismatch")
	}
	if err := RemoveVerified(dir, info, digest, nil); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir.Name()); err != nil || len(entries) != 0 {
		t.Fatal("cleanup left an entry")
	}
}

func TestCleanupCannotDeleteReplacementForEmptyDirectory(t *testing.T) {
	dir, _, _, _ := cleanupFixture(t)
	if err := dir.Mkdir("session", 0700); err != nil {
		t.Fatal(err)
	}
	info, err := DirectoryIdentity(filepath.Join(dir.Name(), "session"))
	if err != nil {
		t.Fatal(err)
	}
	if err := dir.Rename("session", "prior"); err != nil {
		t.Fatal(err)
	}
	if err := dir.WriteFile("session", []byte("notes"), 0600); err != nil {
		t.Fatal(err)
	}
	RemoveEmptyDir(dir, info)
	if b, err := dir.ReadFile("session"); err != nil || string(b) != "notes" {
		t.Fatal("removed unrelated file")
	}
}

func TestCleanupDirectoryIdentitySurvivesNameReuse(t *testing.T) {
	dir, _, _, _ := cleanupFixture(t)
	if err := dir.Mkdir("session", 0700); err != nil {
		t.Fatal(err)
	}
	info, err := DirectoryIdentity(filepath.Join(dir.Name(), "session"))
	if err != nil {
		t.Fatal(err)
	}
	if err := dir.Rename("session", "original"); err != nil {
		t.Fatal(err)
	}
	if err := dir.Mkdir("session", 0700); err != nil {
		t.Fatal(err)
	}
	RemoveEmptyDir(dir, info)
	if now, err := dir.Lstat("session"); err != nil || !now.IsDir() {
		t.Fatal("removed new empty directory")
	}
	current, err := DirectoryIdentity(filepath.Join(dir.Name(), "session"))
	if err != nil {
		t.Fatal(err)
	}
	RemoveEmptyDir(dir, current)
	if _, err := dir.Lstat("session"); !os.IsNotExist(err) {
		t.Fatal("verified empty directory was not removed")
	}
}
