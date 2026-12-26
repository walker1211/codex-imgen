package parser

import (
	"net/url"
	"path/filepath"
	"strings"
)

// FileURI encodes a local absolute path. A Windows drive belongs in the
// URI path (/C:/...), never in the authority.
func FileURI(path string) string {
	path = filepath.ToSlash(path)
	if hasDriveRoot(path) {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func hasDriveRoot(path string) bool {
	return len(path) >= 3 && path[1:3] == ":/" &&
		('A' <= path[0] && path[0] <= 'Z' || 'a' <= path[0] && path[0] <= 'z')
}

// A drive letter is case-insensitive even when a directory on that volume
// is case-sensitive. Keep all directory and file components exact.
func sameLocalPath(a, b string) bool {
	return a == b || (filepath.Separator == '\\' && len(a) >= 3 && len(a) == len(b) &&
		a[1:3] == `:\` && a[1:] == b[1:] && strings.EqualFold(a[:1], b[:1]))
}

func localFilePath(uri string) (string, bool) {
	if !strings.HasPrefix(uri, "file:///") || strings.ContainsAny(uri, "?#") {
		return "", false
	}
	u, err := url.Parse(uri)
	if err != nil || strings.ContainsRune(u.Path, 0) {
		return "", false
	}
	path := u.Path
	if filepath.Separator == '\\' {
		// Only a local drive is supported. Localize rejects traversal, mixed
		// separators, device names and alternate data streams in the suffix.
		path = strings.TrimPrefix(path, "/")
		if !hasDriveRoot(path) {
			return "", false
		}
		name, err := filepath.Localize(path[3:])
		if err != nil {
			return "", false
		}
		path = filepath.FromSlash(path[:3]) + name
	}
	return path, filepath.IsAbs(path) && filepath.Clean(path) == path
}
