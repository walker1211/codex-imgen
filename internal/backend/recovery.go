package backend

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/walker1211/codex-imgen/internal/files"
	"github.com/walker1211/codex-imgen/internal/parser"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

type verifiedImage struct {
	parser.ImageResult
	ext          string
	data         []byte
	info         os.FileInfo
	root, thread os.FileInfo
}

func sameDirectory(path string, expected os.FileInfo) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && os.SameFile(expected, info)
}

func (r verifiedImage) sameParents() bool {
	dir := filepath.Dir(r.Path)
	return sameDirectory(filepath.Dir(dir), r.root) && sameDirectory(dir, r.thread)
}

func (r verifiedImage) unchanged() bool {
	info, err := os.Lstat(r.Path)
	return err == nil && os.SameFile(info, r.info) && info.Size() == r.info.Size() && info.ModTime().Equal(r.info.ModTime()) && r.sameParents()
}

func matchesFile(path string, data []byte) bool {
	return verifiedCopy(path, data) != nil
}

func verifiedCopy(path string, data []byte) os.FileInfo {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(data)) {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !matchesContents(f, data) {
		return nil
	}
	now, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, now) || !info.ModTime().Equal(now.ModTime()) || now.Size() != info.Size() {
		return nil
	}
	return opened
}

// Compare in bounded chunks, including when several large images finish
// concurrently. ReadAt does not change a reservation's write offset.
func matchesContents(f *os.File, data []byte) bool {
	buf := make([]byte, min(32<<10, len(data)))
	for off := 0; off < len(data); {
		n := min(len(buf), len(data)-off)
		if _, err := f.ReadAt(buf[:n], int64(off)); err != nil || !bytes.Equal(buf[:n], data[off:off+n]) {
			return false
		}
		off += n
	}
	info, err := f.Stat()
	return err == nil && info.Size() == int64(len(data))
}

func (r verifiedImage) matchesSource() bool {
	return r.sameParents() && matchesFile(r.Path, r.data) && r.unchanged()
}

// Remove only the verified file. A late write must not cause recursive removal
// of new content in the thread directory.
func (r verifiedImage) cleanup(delivered string, copyInfo os.FileInfo) error {
	dir := filepath.Dir(r.Path)
	root, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return nil
	}
	defer root.Close()
	if info, err := root.Stat("."); err != nil || !os.SameFile(info, r.root) {
		return nil
	}
	thread, err := root.OpenRoot(filepath.Base(dir))
	if err != nil {
		return nil
	}
	if info, err := thread.Stat("."); err != nil || !os.SameFile(info, r.thread) {
		_ = thread.Close()
		return nil
	}
	entries, err := fs.ReadDir(thread.FS(), ".")
	if err != nil || len(entries) != 1 || entries[0].Name() != r.info.Name() || !r.matchesSource() {
		_ = thread.Close()
		return nil
	}
	digest := imageDigest(r.data)
	copyIntact := true
	err = r.removeVerifiedSource(root, thread, digest, func() bool {
		copyIntact = files.MatchesSnapshot(delivered, copyInfo, digest)
		return copyIntact
	})
	if !copyIntact {
		return errOutputChanged
	}
	return err
}

// Resolve both deletions relative to the verified directories. Swapping a
// parent for one with a hard link to the image must not redirect cleanup.
func (r verifiedImage) removeVerifiedSource(root, thread *os.Root, digest string, allow func() bool) error {
	err := files.RemoveVerified(thread, r.info, digest, allow)
	_ = thread.Close() // Windows requires this before removing the empty directory.
	if err != nil {
		return err
	}
	// Remove only the original thread, and only if still empty.
	files.RemoveEmptyDir(root, r.thread)
	return nil
}

// Pin the directory while Codex runs. Snapshot only the existing thread
// names, without inspecting files belonging to other sessions.
type recoveryWindow struct {
	root      string
	handle    *os.File
	directory os.FileInfo
	existing  map[string]bool
	started   time.Time
}

// A thread ID may spell the same directory differently from ReadDir.
// Match canonical equivalents and full case folds before allowing clock skew.
func threadNameKey(name string) string {
	return norm.NFD.String(cases.Fold().String(norm.NFD.String(name)))
}

func beginRecovery(home string) recoveryWindow {
	root := filepath.Join(home, "generated_images")
	// A first run must have a directory identity before the child starts.
	if err := os.MkdirAll(root, 0700); err != nil {
		return recoveryWindow{}
	}
	dir, err := os.Open(root)
	if err != nil {
		return recoveryWindow{}
	}
	info, err := dir.Stat()
	if err != nil || !sameDirectory(root, info) {
		_ = dir.Close()
		return recoveryWindow{}
	}
	entries, err := dir.ReadDir(-1)
	if err != nil || !sameDirectory(root, info) {
		_ = dir.Close()
		return recoveryWindow{}
	}
	existing := make(map[string]bool, len(entries))
	for _, entry := range entries {
		existing[threadNameKey(entry.Name())] = true
	}
	return recoveryWindow{root: root, handle: dir, directory: info, existing: existing, started: time.Now()}
}

// Only recover a single, complete image written by this invocation. Never
// follow a Saved-to URI or search other sessions when the command timed out.
func (w recoveryWindow) completedPNG(thread string, quiet time.Duration) (verifiedImage, bool) {
	return w.completedImage(thread, quiet, true)
}

func (w recoveryWindow) completedImage(thread string, quiet time.Duration, pngOnly bool) (verifiedImage, bool) {
	var none verifiedImage
	if w.existing == nil || w.existing[threadNameKey(thread)] || !filepath.IsLocal(thread) || filepath.Base(thread) != thread || thread == "." {
		return none, false
	}
	dir := filepath.Join(w.root, thread)
	if !sameDirectory(w.root, w.directory) {
		return none, false
	}
	threadDir, err := files.DirectoryIdentity(dir)
	if err != nil {
		return none, false
	}
	if runtime.GOOS == "windows" {
		// A short (8.3) alias or a trailing dot can resolve to an old
		// directory without matching any name in the pre-launch snapshot.
		children, err := os.ReadDir(w.root)
		if err != nil || !slices.ContainsFunc(children, func(e os.DirEntry) bool { return e.Name() == thread }) {
			return none, false
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || (pngOnly && !strings.EqualFold(filepath.Ext(entries[0].Name()), ".png")) {
		return none, false
	}
	// Filesystem timestamps can lag the process clock. Allow one second
	// for timestamp granularity only after ruling out pre-existing sessions.
	info, err := entries[0].Info()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxImageBytes || info.ModTime().Before(w.started.Add(-time.Second)) || time.Since(info.ModTime()) < quiet {
		return none, false
	}
	path := filepath.Join(dir, info.Name())
	f, err := os.Open(path)
	if err != nil {
		return none, false
	}
	defer f.Close()
	if curr, err := f.Stat(); err != nil || !os.SameFile(info, curr) {
		return none, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxImageBytes+1))
	if err != nil || int64(len(data)) != info.Size() {
		return none, false
	}
	ext := files.ImageExtension(data)
	if ext == "" || (pngOnly && ext != ".png") {
		return none, false
	}
	r := verifiedImage{
		ImageResult: parser.ImageResult{Path: path, URI: parser.FileURI(path)},
		ext:         ext,
		info:        info,
		root:        w.directory,
		thread:      threadDir,
		data:        data,
	}
	return r, r.unchanged()
}
