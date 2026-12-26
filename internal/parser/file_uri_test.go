package parser

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestFileURIDriveEncoding(t *testing.T) {
	const want = "file:///d:/a%20b/%E5%9B%BE%23%25.png"
	if FileURI(filepath.FromSlash("d:/a b/图#%.png")) != want {
		t.Fatal("expected an escaped drive path with an empty authority")
	}
}

func TestFileURIRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "目录 A", "图 #100%.png")
	uri := FileURI(path)
	if !strings.HasPrefix(uri, "file:///") || !strings.HasSuffix(uri, "/%E7%9B%AE%E5%BD%95%20A/%E5%9B%BE%20%23100%25.png") {
		t.Fatal("unexpected local file URI encoding")
	}
	got, err := ExtractImageResult("Saved to: "+uri, "")
	if err != nil || got.Path != path || got.URI != uri {
		t.Fatal("local file URI did not round trip")
	}
}

func TestFileURIRejectsUnsafePaths(t *testing.T) {
	base := FileURI(t.TempDir())
	for _, uri := range []string{
		"file://remote" + strings.TrimPrefix(base, "file://") + "/image.png",
		"file://user@" + strings.TrimPrefix(base, "file://") + "/image.png",
		"file:relative.png", "file:///bad%xx", base + "/bad%00.png",
		base + "/image.png?data", base + "/image.png#fragment",
		base + "/sub/../image.png", base + "/%2e%2e/image.png",
		base + "/./image.png", base + "//image.png",
	} {
		if _, err := ExtractImageResult("Saved to: "+uri, ""); err != ErrImagePathNotFound {
			t.Error("accepted an unsafe file URI")
		}
	}
}
