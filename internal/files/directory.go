package files

import (
	"errors"
	"os"
	"path/filepath"
)

// ResolveDirectory returns the physical, absolute path of an existing
// directory. Resolve symlinks before "..", including links in the shell's PWD.
// filepath.Abs and Join clean paths before looking at the filesystem.
func ResolveDirectory(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return "", errors.New("directory unavailable")
	}
	if !filepath.IsAbs(path) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		path = cwd + string(os.PathSeparator) + path
	}
	dir, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if resolved, err := os.Lstat(dir); err != nil || !os.SameFile(info, resolved) {
		return "", errors.New("directory changed")
	}
	return dir, nil
}

// DirectoryIdentity captures a stable ID now. On Windows, Lstat by itself
// may defer looking up the file ID until the first call to os.SameFile.
func DirectoryIdentity(path string) (os.FileInfo, error) {
	entry, err := os.Lstat(path)
	if err != nil || !entry.IsDir() {
		return nil, errors.New("directory unavailable")
	}
	dir, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil || !os.SameFile(entry, info) {
		return nil, errors.New("directory changed")
	}
	return info, nil
}
