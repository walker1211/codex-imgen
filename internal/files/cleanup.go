package files

import (
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"
	"os"
	"path/filepath"
)

type snapshotWriter struct {
	dst    io.Writer
	digest hash.Hash
}

func (w snapshotWriter) Write(p []byte) (int, error) {
	// A full disk can leave a partial write. Hash only the bytes on disk.
	n, err := w.dst.Write(p)
	_, _ = w.digest.Write(p[:n])
	return n, err
}

// CopySnapshot records the bytes written even if the copy was interrupted.
func CopySnapshot(dst io.Writer, src io.Reader) (int64, string, error) {
	w := snapshotWriter{dst, sha256.New()}
	n, err := io.Copy(w, src)
	return n, hex.EncodeToString(w.digest.Sum(nil)), err
}

// RemoveFrom is for callers that did not keep the parent open across a request.
// Never follow a replacement directory, even if it contains the same hard link.
func RemoveFrom(path string, parent, info os.FileInfo, digest string) {
	dir, err := os.OpenRoot(path)
	if err != nil {
		return
	}
	defer dir.Close()
	if current, err := dir.Stat("."); err == nil && os.SameFile(parent, current) {
		_ = RemoveVerified(dir, info, digest, nil)
	}
}

// RemoveVerified only cleans regular files with an exact identity and digest.
// An unprovable match or a busy reference is a reason to skip cleanup.
// If supplied, allow rechecks the delivered copy just before deletion.
func RemoveVerified(dir *os.Root, info os.FileInfo, digest string, allow func() bool) error {
	if info == nil || !info.Mode().IsRegular() || len(digest) != sha256.Size*2 ||
		!filepath.IsLocal(info.Name()) || filepath.Base(info.Name()) != info.Name() {
		return nil
	}
	if now, err := dir.Lstat(info.Name()); err != nil || !sameVersion(now, info) {
		return nil
	}
	return removeFile(dir, info, digest, allow)
}

func sameVersion(current, info os.FileInfo) bool {
	return os.SameFile(current, info) && current.Size() == info.Size() && current.ModTime().Equal(info.ModTime())
}

func verifiedContents(f *os.File, info os.FileInfo, digest string) bool {
	if opened, err := f.Stat(); err != nil || !sameVersion(opened, info) {
		return false
	}
	h := sha256.New()
	n, err := io.Copy(h, io.NewSectionReader(f, 0, info.Size()))
	if err != nil || n != info.Size() || hex.EncodeToString(h.Sum(nil)) != digest {
		return false
	}
	now, err := f.Stat()
	return err == nil && sameVersion(now, info)
}

// MatchesSnapshot rejects same-size edits even if timestamps were restored.
func MatchesSnapshot(path string, info os.FileInfo, digest string) bool {
	if current, err := os.Lstat(path); err != nil || !sameVersion(current, info) {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if !verifiedContents(f, info, digest) {
		return false
	}
	current, err := os.Lstat(path)
	return err == nil && sameVersion(current, info)
}
