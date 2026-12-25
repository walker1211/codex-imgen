package store

import (
	"os"

	"golang.org/x/sys/windows"
)

func claimDatabase(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	// Reserve one byte far beyond SQLite's data and locking ranges.
	pos := windows.Overlapped{OffsetHigh: 1 << 28}
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &pos); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}
