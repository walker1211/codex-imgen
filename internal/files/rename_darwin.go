package files

import "golang.org/x/sys/unix"

func renameExclusive(src, dst int, name string) error {
	return unix.RenameatxNp(src, name, dst, name, unix.RENAME_EXCL)
}
