//go:build unix

package backend

import (
	"os"

	"golang.org/x/sys/unix"
)

// Lock the input inode, not the output directory. Other readers can share it,
// and a cleaner never waits for a reader or an unresponsive process.
func pinReference(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB)
}
