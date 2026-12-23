package files

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"golang.org/x/image/webp"
)

const (
	MaxImageBytes  = 32 << 20
	maxImagePixels = 24_000_000
)

func ValidImageFile(path string) bool {
	return VerifiedImageFile(path) != nil
}

// VerifiedImageFile returns the identity of the verified file for deduplication.
// Check the digest and decode the same bytes, then reject path replacements.
func VerifiedImageFile(path string) os.FileInfo {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxImageBytes {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil
	}
	if _, digest, ok := ParseCodexDelivery(filepath.Base(path)); ok {
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != digest {
			return nil
		}
	}
	if ImageExtension(data) == "" {
		return nil
	}
	now, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, now) || info.Size() != now.Size() || !info.ModTime().Equal(now.ModTime()) {
		return nil
	}
	return info
}

// Providers may return a different format from the requested PNG. Keep
// the original bytes and derive the filename only from a verified image.
func ImageExtension(raw []byte) string {
	if len(raw) == 0 || len(raw) > MaxImageBytes {
		return ""
	}
	switch http.DetectContentType(raw) {
	case "image/png":
		if DecodePNG(raw) != nil {
			return ".png"
		}
	case "image/jpeg":
		if decodeBounded(raw, jpeg.DecodeConfig, func(_ *bytes.Reader) (image.Image, error) {
			reader := &jpegReader{rest: raw}
			img, err := jpeg.Decode(reader)
			if len(reader.rest) != 0 || len(reader.segment) != 0 {
				return nil, io.ErrUnexpectedEOF
			}
			return img, err
		}) != nil {
			return ".jpg"
		}
	case "image/webp":
		if singleWebPFrame(raw) && decodeBounded(raw, webp.DecodeConfig, func(r *bytes.Reader) (image.Image, error) { return webp.Decode(r) }) != nil {
			return ".webp"
		}
	}
	return ""
}

// The decoder stops at the first frame. Check the complete RIFF envelope
// as well, including padded chunk lengths and the static image contract.
func singleWebPFrame(raw []byte) bool {
	if len(raw) < 12 || int(binary.LittleEndian.Uint32(raw[4:8])) != len(raw)-8 {
		return false
	}
	frames := 0
	for chunks := raw[12:]; len(chunks) > 0; {
		if len(chunks) < 8 {
			return false
		}
		n := int64(binary.LittleEndian.Uint32(chunks[4:8]))
		end := 8 + n + n%2
		if end > int64(len(chunks)) {
			return false
		}
		switch string(chunks[:4]) {
		case "VP8 ", "VP8L":
			frames++
		case "ANIM", "ANMF":
			return false
		case "VP8X":
			if n != 10 || chunks[8]&2 != 0 || frames != 0 {
				return false
			}
		}
		chunks = chunks[end:]
	}
	return frames == 1
}

// JPEG buffers ahead. End each read segment at the next EOI marker so
// bytes after the real end stay visible, even with an embedded thumbnail.
type jpegReader struct{ rest, segment []byte }

func (r *jpegReader) Read(p []byte) (int, error) {
	if len(r.segment) == 0 {
		if len(r.rest) == 0 {
			return 0, io.EOF
		}
		n := bytes.Index(r.rest, []byte{0xff, 0xd9})
		if n < 0 {
			return 0, io.ErrUnexpectedEOF
		}
		r.segment, r.rest = r.rest[:n+2], r.rest[n+2:]
	}
	n := copy(p, r.segment)
	r.segment = r.segment[n:]
	return n, nil
}

func DecodePNG(raw []byte) image.Image {
	return decodeBounded(raw, png.DecodeConfig, func(r *bytes.Reader) (image.Image, error) {
		img, err := png.Decode(r)
		if r.Len() != 0 {
			return nil, io.ErrUnexpectedEOF
		}
		return img, err
	})
}

func decodeBounded(raw []byte, config func(io.Reader) (image.Config, error), decode func(*bytes.Reader) (image.Image, error)) image.Image {
	if len(raw) == 0 || len(raw) > MaxImageBytes {
		return nil
	}
	cfg, err := config(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImagePixels/cfg.Height {
		return nil
	}
	img, err := decode(bytes.NewReader(raw))
	if err != nil || img.Bounds().Dx() != cfg.Width || img.Bounds().Dy() != cfg.Height {
		return nil
	}
	return img
}
