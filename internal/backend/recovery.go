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

// Only recover a single, complete image written by this invocation. Never
// follow a Saved-to URI or search other sessions when the command timed out.
func completedPNG(home, thread string, started time.Time, quiet time.Duration) (recoveredPNG, bool) {
	var none recoveredPNG
	if !filepath.IsLocal(thread) || filepath.Base(thread) != thread || thread == "." {
		return none, false
	}
	root := filepath.Join(home, "generated_images")
	dir := filepath.Join(root, thread)
	for _, d := range []string{root, dir} {
		if info, err := os.Lstat(d); err != nil || !info.IsDir() {
			return none, false
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || !strings.EqualFold(filepath.Ext(files[0].Name()), ".png") {
		return none, false
	}
	info, err := files[0].Info()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxImageBytes || info.ModTime().Before(started) || time.Since(info.ModTime()) < quiet {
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
