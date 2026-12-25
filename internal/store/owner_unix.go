//go:build unix

package store

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// On macOS a flock on the database conflicts with SQLite's own byte-range
// locks. Use a stable adjacent file and leave it in place after unlocking.
func claimDatabase(path string) (*os.File, error) {
	var stat unix.Stat_t
	if err := unix.Stat(path, &stat); err == nil {
		if stat.Nlink > 1 {
			return nil, errors.New("database has multiple hard links")
		}
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	} else if _, linkErr := os.Lstat(path); !os.IsNotExist(linkErr) {
		return nil, errors.New("cannot resolve service database path")
	}
	f, err := os.OpenFile(path+".serve.lock", os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}
