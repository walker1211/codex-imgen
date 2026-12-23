package files

import (
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Open relative to the pinned directory. Denying write and delete sharing
// keeps this entry fixed until the verified handle is closed.
func openForRemoval(dir *os.Root, info os.FileInfo) *os.File {
	parent, err := dir.Open(".")
	if err != nil {
		return nil
	}
	defer parent.Close()
	name, err := windows.NewNTUnicodeString(info.Name())
	if err != nil {
		return nil
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(parent.Fd()), ObjectName: name}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	kind := uint32(windows.FILE_NON_DIRECTORY_FILE)
	if info.IsDir() {
		kind = windows.FILE_DIRECTORY_FILE
	}
	var h windows.Handle
	var iosb windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, windows.FILE_GENERIC_READ|windows.DELETE, &attrs, &iosb, nil, 0,
		windows.FILE_SHARE_READ, windows.FILE_OPEN, kind|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return nil
	}
	return os.NewFile(uintptr(h), info.Name())
}

func markForDeletion(f *os.File) error {
	remove := byte(1)
	err := windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileDispositionInfo, &remove, 1)
	runtime.KeepAlive(f)
	return err
}

func removeFile(dir *os.Root, info os.FileInfo, digest string, allow func() bool) error {
	f := openForRemoval(dir, info)
	if f == nil {
		return nil
	}
	defer f.Close()
	if LockReference(f, true) != nil || !verifiedContents(f, info, digest) || (allow != nil && !allow()) {
		return nil
	}
	return markForDeletion(f)
}

func RemoveEmptyDir(dir *os.Root, info os.FileInfo) {
	if info == nil || !info.IsDir() {
		return
	}
	f := openForRemoval(dir, info)
	if f == nil {
		return
	}
	defer f.Close()
	if now, err := f.Stat(); err == nil && os.SameFile(now, info) {
		_ = markForDeletion(f)
	}
}

// LockReference reserves one byte beyond image data. Shared readers and
// external edits remain possible, while cleanup requires an exclusive lock.
func LockReference(f *os.File, exclusive bool) error {
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	pos := windows.Overlapped{OffsetHigh: 1 << 28}
	err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &pos)
	runtime.KeepAlive(f)
	return err
}
