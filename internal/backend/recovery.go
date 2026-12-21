package backend

import (
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/walker1211/codex-imgen/internal/parser"
)

type recoveredPNG struct {
	parser.ImageResult
	data []byte
	info os.FileInfo
}

func (r recoveredPNG) unchanged() bool {
	info, err := os.Lstat(r.Path)
	return err == nil && os.SameFile(info, r.info) && info.Size() == r.info.Size() && info.ModTime().Equal(r.info.ModTime())
}

// Remove only the verified file. A late write must not cause recursive removal
// of new content in the thread directory.
func (r recoveredPNG) cleanup() error {
	dir := filepath.Dir(r.Path)
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || !r.unchanged() {
		return nil
	}
	if err := os.Remove(r.Path); err != nil {
		return err
	}
	// A concurrent writer may have made the directory nonempty.
	_ = os.Remove(dir)
	return nil
}

// A new codex exec gets its own thread. Snapshot names only, without
// inspecting any files belonging to other sessions.
type recoveryWindow struct {
	root     string
	existing map[string]bool
	started  time.Time
}

func beginRecovery(home string) recoveryWindow {
	root := filepath.Join(home, "generated_images")
	entries, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		return recoveryWindow{}
	}
	existing := make(map[string]bool, len(entries))
	for _, entry := range entries {
		existing[entry.Name()] = true
	}
	return recoveryWindow{root: root, existing: existing, started: time.Now()}
}

// Only recover a single, complete image written by this invocation. Never
// follow a Saved-to URI or search other sessions when the command timed out.
func (w recoveryWindow) completedPNG(thread string, quiet time.Duration) (recoveredPNG, bool) {
	var none recoveredPNG
	if w.existing == nil || w.existing[thread] || !filepath.IsLocal(thread) || filepath.Base(thread) != thread || thread == "." {
		return none, false
	}
	dir := filepath.Join(w.root, thread)
	for _, d := range []string{w.root, dir} {
		if info, err := os.Lstat(d); err != nil || !info.IsDir() {
			return none, false
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || !strings.EqualFold(filepath.Ext(files[0].Name()), ".png") {
		return none, false
	}
	// Filesystem timestamps can lag the process clock. Allow one second
	// for timestamp granularity only after ruling out pre-existing sessions.
	info, err := files[0].Info()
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
	if err != nil || int64(len(data)) != info.Size() || !validPNG(data) {
		return none, false
	}
	r := recoveredPNG{
		ImageResult: parser.ImageResult{Path: path, URI: (&url.URL{Scheme: "file", Path: path}).String()},
		info:        info,
		data:        data,
	}
	return r, r.unchanged()
}
