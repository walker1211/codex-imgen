//go:build unix && !darwin && !linux

package files

import "errors"

// Keep the original when this platform has no supported no-replace move.
func renameExclusive(src, dst int, name string) error {
	return errors.ErrUnsupported
}
