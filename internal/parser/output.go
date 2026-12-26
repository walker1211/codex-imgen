package parser

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

var ErrImagePathNotFound = errors.New("image path not found in codex output")

type ImageResult struct {
	URI  string
	Path string
}

type threadStartedEvent struct {
	Type     string `json:"type"`
	ThreadID string `json:"thread_id"`
}

// ExtractImageResult identifies a single candidate. The backend must still
// check the invocation's snapshot and decode the file before delivery.
func ExtractImageResult(output string, codexHome string) (ImageResult, error) {
	thread, valid := OutputThread(output)
	if !valid {
		return ImageResult{}, ErrImagePathNotFound
	}
	var saved ImageResult
	lines := strings.Split(output, "\n")
	for i, line := range lines {
		value, ok := strings.CutPrefix(strings.TrimSpace(line), "Saved to:")
		if !ok {
			continue
		}
		if value == "" && i+1 < len(lines) {
			value = lines[i+1]
		}
		uri := strings.TrimSpace(value)
		path, ok := localFilePath(uri)
		if !ok || (saved.Path != "" && !sameLocalPath(saved.Path, path)) {
			return ImageResult{}, ErrImagePathNotFound
		}
		saved = ImageResult{URI: uri, Path: path}
	}
	if codexHome == "" && saved.Path != "" {
		return saved, nil
	}
	if thread == "" && saved.Path != "" {
		thread = filepath.Base(filepath.Dir(saved.Path))
	}
	if codexHome == "" || !validThread(thread) {
		return ImageResult{}, ErrImagePathNotFound
	}
	dir := filepath.Join(codexHome, "generated_images", thread)
	if saved.Path != "" && !sameLocalPath(filepath.Dir(saved.Path), dir) {
		return ImageResult{}, ErrImagePathNotFound
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || !entries[0].Type().IsRegular() {
		return ImageResult{}, ErrImagePathNotFound
	}
	switch strings.ToLower(filepath.Ext(entries[0].Name())) {
	case ".png", ".jpg", ".jpeg", ".webp":
	default:
		return ImageResult{}, ErrImagePathNotFound
	}
	path := filepath.Join(dir, entries[0].Name())
	if saved.Path != "" && !sameLocalPath(saved.Path, path) {
		return ImageResult{}, ErrImagePathNotFound
	}
	return ImageResult{Path: path, URI: FileURI(path)}, nil
}

func validThread(thread string) bool {
	return filepath.IsLocal(thread) && filepath.Base(thread) == thread && thread != "."
}

// OutputThread distinguishes no thread event ("", true) from invalid or
// conflicting events ("", false). Ambiguous runs must never be replayed.
func OutputThread(output string) (string, bool) {
	var thread string
	for line := range strings.SplitSeq(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "{") {
			continue
		}
		var event threadStartedEvent
		if err := json.Unmarshal([]byte(trimmed), &event); err != nil {
			// A truncated event or a non-string ID still indicates that
			// execution may already have produced an image.
			if event.Type == "thread.started" || strings.Contains(trimmed, "thread.started") {
				return "", false
			}
			continue
		}
		if event.Type != "thread.started" {
			continue
		}
		if !validThread(event.ThreadID) || (thread != "" && event.ThreadID != thread) {
			return "", false
		}
		thread = event.ThreadID
	}
	return thread, true
}
