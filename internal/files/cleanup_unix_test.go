//go:build darwin || linux

package files

import (
	"os"
	"testing"
)

// Change the public entry after the very last check on the open file.
// The original implementation unlinked the replacement at this point.
func TestCleanupLastNameSwap(t *testing.T) {
	for _, mode := range []string{"different", "identical", "symlink", "directory", "edited"} {
		t.Run(mode, func(t *testing.T) {
			dir, f, info, digest := cleanupFixture(t)
			name := info.Name()
			if !verifiedContents(f, info, digest) {
				t.Fatal("fixture did not pass the final check")
			}
			if mode != "edited" {
				if err := dir.Rename(name, "original"); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			switch mode {
			case "identical":
				err = dir.WriteFile(name, []byte("original"), 0600)
			case "symlink":
				err = dir.Symlink("original", name)
			case "directory":
				err = dir.Mkdir(name, 0700)
			default:
				err = dir.WriteFile(name, []byte("modified"), 0600)
				if err == nil && mode == "edited" {
					err = dir.Chtimes(name, info.ModTime(), info.ModTime())
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			replacement, err := dir.Lstat(name)
			if err != nil {
				t.Fatal(err)
			}
			if err := removeChecked(dir, f, info, digest, nil); err != nil {
				t.Fatal(err)
			}
			if now, err := dir.Lstat(name); err != nil || !os.SameFile(now, replacement) {
				t.Fatal("removed the replacement")
			}
			if mode != "edited" {
				if b, err := dir.ReadFile("original"); err != nil || string(b) != "original" {
					t.Fatal("changed the original")
				}
			}
			want := 2
			if mode == "edited" {
				want = 1
			}
			if names, err := os.ReadDir(dir.Name()); err != nil || len(names) != want {
				t.Fatal("unexpected cleanup artifacts")
			}
		})
	}
}

func TestCleanupRestoreNeverOverwrites(t *testing.T) {
	dir, f, info, digest := cleanupFixture(t)
	name := info.Name()
	if err := dir.Mkdir("holding", 0700); err != nil {
		t.Fatal(err)
	}
	holding, err := dir.OpenRoot("holding")
	if err != nil {
		t.Fatal(err)
	}
	defer holding.Close()
	if err := holding.WriteFile(name, []byte("displaced"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := moveExclusive(dir, holding, name); err == nil {
		t.Fatal("overwrote occupied destination")
	}
	// Someone has already recreated the public name when the displaced
	// entry fails verification. The two entries must both survive.
	if err := finishRemoval(dir, holding, f, info, digest, nil); err != nil {
		t.Fatal(err)
	}
	if b, err := holding.ReadFile(name); err != nil || string(b) != "displaced" {
		t.Fatal("lost the displaced file")
	}
	if b, err := dir.ReadFile(name); err != nil || string(b) != "original" {
		t.Fatal("overwrote the new public entry")
	}
}

func TestCleanupPublicNameReusedDuringRemoval(t *testing.T) {
	dir, f, info, digest := cleanupFixture(t)
	name := info.Name()
	if err := dir.Mkdir("holding", 0700); err != nil {
		t.Fatal(err)
	}
	holding, err := dir.OpenRoot("holding")
	if err != nil {
		t.Fatal(err)
	}
	defer holding.Close()
	if err := moveExclusive(dir, holding, name); err != nil {
		t.Fatal(err)
	}
	if err := dir.WriteFile(name, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := finishRemoval(dir, holding, f, info, digest, nil); err != nil {
		t.Fatal(err)
	}
	if b, err := dir.ReadFile(name); err != nil || string(b) != "new" {
		t.Fatal("removed new public entry")
	}
	if _, err := holding.Lstat(name); !os.IsNotExist(err) {
		t.Fatal("verified old entry not cleaned")
	}
}
