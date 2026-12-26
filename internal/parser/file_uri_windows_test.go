package parser

import "testing"

func TestWindowsLocalFileURI(t *testing.T) {
	const uri = "file:///C:/work%20space/%E5%9B%BE.png"
	const path = `C:\work space\图.png`
	got, err := ExtractImageResult("Saved to:\r\n"+uri+"\r\n", "")
	if err != nil || got.Path != path || FileURI(got.Path) != uri {
		t.Fatal("failed to convert a local Windows file URI")
	}
	for _, invalid := range []string{
		"file:///image.png", "file:///C:relative.png", "file:///1:/image.png",
		"file:////remote/share/image.png", "file:////?/C:/image.png",
		"file:///C:/dir%5Cimage.png", "file:///C:/dir/..%5Cimage.png",
		"file:///C:/image.png:stream", "file:///C:/NUL/image.png",
	} {
		if _, err := ExtractImageResult("Saved to: "+invalid, ""); err != ErrImagePathNotFound {
			t.Error("accepted an unsafe Windows file URI")
		}
	}
}
