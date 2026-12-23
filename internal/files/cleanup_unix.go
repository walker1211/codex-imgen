//go:build unix

package files

import (
	"crypto/rand"
	"os"

	"golang.org/x/sys/unix"
)

func removeFile(dir *os.Root, info os.FileInfo, digest string, allow func() bool) error {
	f, err := dir.OpenFile(info.Name(), os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil || !verifiedContents(f, info, digest) {
		return nil
	}
	return removeChecked(dir, f, info, digest, allow)
}

// Unix unlink cannot compare the inode. Move the entry out of the public
// namespace first, then verify what actually moved while still holding the
// original file lock. Both moves must refuse to overwrite another entry.
func removeChecked(dir *os.Root, f *os.File, info os.FileInfo, digest string, allow func() bool) error {
	name := info.Name()
	private := ".imgen-cleanup-" + rand.Text()
	if dir.Mkdir(private, 0700) != nil {
		return nil
	}
	created, err := dir.Lstat(private)
	if err != nil || !created.IsDir() {
		return nil
	}
	defer RemoveEmptyDir(dir, created)
	holding, err := dir.OpenRoot(private)
	if err != nil {
		return nil
	}
	defer holding.Close()
	if opened, err := holding.Stat("."); err != nil || !os.SameFile(opened, created) {
		return nil
	}
	if moveExclusive(dir, holding, name) != nil {
		return nil
	}
	return finishRemoval(dir, holding, f, info, digest, allow)
}

func finishRemoval(dir, holding *os.Root, f *os.File, info os.FileInfo, digest string, allow func() bool) error {
	name := info.Name()
	var removeErr error
	if moved, err := holding.Lstat(name); err == nil && sameVersion(moved, info) && verifiedContents(f, info, digest) && (allow == nil || allow()) {
		if current, err := holding.Lstat(name); err == nil && sameVersion(current, info) {
			removeErr = holding.Remove(name)
			if removeErr == nil {
				return nil
			}
		}
	}
	// A concurrent creator wins the public name. In that case retain the
	// displaced entry in the private directory for manual recovery.
	_ = moveExclusive(holding, dir, name)
	return removeErr
}

func moveExclusive(from, to *os.Root, name string) error {
	src, err := from.Open(".")
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := to.Open(".")
	if err != nil {
		return err
	}
	defer dst.Close()
	return renameExclusive(int(src.Fd()), int(dst.Fd()), name)
}

// RemoveEmptyDir must never fall back to unlinking a regular file at the
// directory name. New contents also make the directory ineligible.
func RemoveEmptyDir(dir *os.Root, info os.FileInfo) {
	if info == nil || !info.IsDir() {
		return
	}
	parent, err := dir.Open(".")
	if err != nil {
		return
	}
	defer parent.Close()
	if now, err := dir.Lstat(info.Name()); err == nil && os.SameFile(now, info) {
		_ = unix.Unlinkat(int(parent.Fd()), info.Name(), unix.AT_REMOVEDIR)
	}
}
