package backend

import (
	"os"

	"github.com/walker1211/codex-imgen/internal/files"
)

// Some confined openers allow delete sharing. Pin the same byte checked
// by the cleaner even when the input was opened through os.Root.
func pinReference(f *os.File) error {
	return files.LockReference(f, false)
}
