package backend

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/walker1211/codex-imgen/internal/codex"
	"github.com/walker1211/codex-imgen/internal/parser"
	"golang.org/x/sys/windows"
)

func TestWindowsCodexDriveCase(t *testing.T) {
	home := t.TempDir()
	raw := samplePNG(t)
	b := BuiltinCodex{CodexHome: home}
	var source string
	b.Runner = commandRunnerFunc(func(context.Context, codex.Request) (codex.RunResult, error) {
		source = writeSourceImage(t, home, "current", "图 #100%.png", string(raw))
		drive := filepath.VolumeName(source)
		if len(drive) != 2 {
			t.Fatal("expected a local drive")
		}
		changed := strings.ToLower(drive)
		if changed == drive {
			changed = strings.ToUpper(drive)
		}
		saved := "Saved to: " + parser.FileURI(source) + "\r\nSaved to: " + parser.FileURI(changed+source[2:])
		return codex.RunResult{Stdout: `{"type":"thread.started","thread_id":"current"}` + "\r\n" + saved}, nil
	})
	got, err := b.Generate(t.Context(), GenerateRequest{})
	if err != nil || got.Path != source || !matchesFile(got.Path, raw) {
		t.Fatal("drive letter case prevented delivery")
	}
}

func TestWindowsThreadAliases(t *testing.T) {
	home := t.TempDir()
	const thread = "existing-long-thread-name"
	raw := samplePNG(t)
	source := writeSourceImage(t, home, thread, "image.png", string(raw))
	dir := filepath.Dir(source)
	ptr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 32768)
	n, err := windows.GetShortPathName(ptr, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || n >= uint32(len(buf)) {
		t.Fatal("cannot query short name")
	}
	aliases := []string{thread + ".", thread + " "}
	if short := filepath.Base(windows.UTF16ToString(buf[:n])); short != thread {
		aliases = append(aliases, short)
	} else {
		t.Log("8.3 names unavailable on this volume")
	}
	window := beginRecovery(home)
	if window.handle == nil {
		t.Fatal("missing recovery window")
	}
	defer window.handle.Close()
	for _, alias := range aliases {
		if _, ok := window.completedImage(alias, 0, false); ok {
			t.Fatal("accepted an alias of a preexisting thread")
		}
	}
	// Even a newly created directory must use its actual spelling.
	writeSourceImage(t, home, "actual", "image.png", string(raw))
	if _, ok := window.completedPNG("ACTUAL", 0); ok {
		t.Fatal("accepted an alias of a newly created thread")
	}
	if _, ok := window.completedPNG("actual", 0); !ok || !matchesFile(source, raw) {
		t.Fatal("lost valid output or modified old source")
	}
}
