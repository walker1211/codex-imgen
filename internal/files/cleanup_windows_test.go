package files

import (
	"errors"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsReferenceLocksAcrossDirectories(t *testing.T) {
	dir, info, digest := closedCleanupFixture(t)
	if err := dir.Mkdir("inputs", 0700); err != nil {
		t.Fatal(err)
	}
	const alias = "inputs/reference.png"
	if err := dir.Link(info.Name(), alias); err != nil {
		t.Fatal(err)
	}
	var readers [2]*os.File
	for i := range readers {
		reader, err := dir.Open(alias)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = reader.Close() })
		if err := LockReference(reader, false); err != nil {
			t.Fatal(err)
		}
		readers[i] = reader
	}
	// The cleanup handle must open successfully. A sharing violation would
	// mask a broken byte-range lock.
	probe := openForRemoval(dir, info)
	if probe == nil {
		t.Fatal("could not open the cleanup handle alongside shared readers")
	}
	err := LockReference(probe, true)
	if closeErr := probe.Close(); closeErr != nil || !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		t.Fatalf("expected a byte-range lock conflict, got %v (close %v)", err, closeErr)
	}
	for _, reader := range readers {
		if err := RemoveVerified(dir, info, digest, nil); err != nil {
			t.Fatal(err)
		}
		if b, err := dir.ReadFile(info.Name()); err != nil || string(b) != "original" {
			t.Fatal("removed an active reference")
		}
		if err := reader.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveVerified(dir, info, digest, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := dir.Lstat(info.Name()); !os.IsNotExist(err) {
		t.Fatal("released reference was not pruned")
	}
	if b, err := dir.ReadFile(alias); err != nil || string(b) != "original" {
		t.Fatal("pruned the other directory's hard link")
	}
}

func TestWindowsCleanupGuardsVerifiedHandle(t *testing.T) {
	dir, info, digest := closedCleanupFixture(t)
	checked := false
	err := RemoveVerified(dir, info, digest, func() bool {
		checked = true
		if f, err := dir.OpenFile(info.Name(), os.O_WRONLY, 0); err == nil {
			_ = f.Close()
			t.Fatal("opened a verified file for writing during cleanup")
		} else if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			t.Fatalf("unexpected write failure: %v", err)
		}
		if err := dir.Rename(info.Name(), "moved.png"); err == nil {
			t.Fatal("renamed a verified file during cleanup")
		}
		return false // the delivered copy disappeared
	})
	if err != nil || !checked {
		t.Fatal("did not reach the final delivery check")
	}
	if err := dir.Rename(info.Name(), "moved.png"); err != nil {
		t.Fatal("source removed or still locked after veto")
	}
	if err := dir.WriteFile(info.Name(), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := dir.Chtimes(info.Name(), info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := RemoveVerified(dir, info, digest, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{info.Name(), "moved.png"} {
		if b, err := dir.ReadFile(name); err != nil || string(b) != "original" {
			t.Fatal("lost the source or its identical replacement")
		}
	}
}
