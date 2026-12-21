package backend

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"io/fs"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/walker1211/codex-imgen/internal/config"
	"github.com/walker1211/codex-imgen/internal/result"
)

const (
	maxImageBytes    = 32 << 20
	maxResponseBytes = 48 << 20
	maxImagePixels   = 24_000_000
)

var (
	imageSize    = regexp.MustCompile(`^(auto|[1-9][0-9]{0,4}x[1-9][0-9]{0,4})$`)
	imageOption  = regexp.MustCompile(`^[a-zA-Z0-9_./:-]{1,160}$`)
	ErrImagesAPI = errors.New("images API")
)

// ImagesAPI sends one non-streaming request per image. The endpoint and
// credentials are selected locally, never by a submitted job or WebSocket.
type ImagesAPI struct {
	base, key           string
	options             config.ImageOptions
	outputDir, inputDir string
	client              *http.Client
}

func NewImagesAPI(base, key string, options config.ImageOptions, outputDir, inputDir string, timeout time.Duration) (*ImagesAPI, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())) {
		return nil, fmt.Errorf("%w: invalid base URL (HTTPS required except loopback)", ErrImagesAPI)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(u.Path, "/v1") {
		u = u.JoinPath("v1")
	}
	key = strings.TrimSpace(key)
	if key == "" || strings.ContainsAny(key, " \r\n\t") {
		return nil, fmt.Errorf("%w: missing or invalid API key", ErrImagesAPI)
	}
	if !imageOption.MatchString(options.Model) || (options.Quality != "" && !imageOption.MatchString(options.Quality)) || (options.Size != "" && !imageSize.MatchString(options.Size)) {
		return nil, fmt.Errorf("%w: invalid model, quality or size", ErrImagesAPI)
	}
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	if outputDir == "" {
		return nil, fmt.Errorf("%w: output directory required", ErrImagesAPI)
	}
	dir, err := filepath.Abs(outputDir)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid output directory", ErrImagesAPI)
	}
	return &ImagesAPI{base: u.String(), key: key, options: options, outputDir: dir, inputDir: inputDir,
		client: &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (g *ImagesAPI) Generate(ctx context.Context, req GenerateRequest) (GenerateResult, error) {
	if err := ctx.Err(); err != nil {
		return GenerateResult{}, fmt.Errorf("%w: %w", ErrImagesAPI, err)
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return GenerateResult{}, fmt.Errorf("%w: prompt required", ErrImagesAPI)
	}
	body, kind, err := g.body(req)
	if err != nil {
		return GenerateResult{}, err
	}
	endpoint := "/images/generations"
	if len(req.Images) > 0 {
		endpoint = "/images/edits"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, g.base+endpoint, bytes.NewReader(body))
	if err != nil {
		return GenerateResult{}, fmt.Errorf("%w: invalid request", ErrImagesAPI)
	}
	request.GetBody = nil
	request.Header.Set("Content-Type", kind)
	request.Header.Set("Authorization", "Bearer "+g.key)
	request.Header.Set("Accept", "application/json")
	// Reserve a private, unique output before sending a billable request.
	if os.MkdirAll(g.outputDir, 0700) != nil {
		return GenerateResult{}, fmt.Errorf("%w: output directory unavailable", ErrImagesAPI)
	}
	file, err := os.CreateTemp(g.outputDir, ".imgen-*.part")
	if err != nil {
		return GenerateResult{}, fmt.Errorf("%w: output unavailable", ErrImagesAPI)
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	defer file.Close()
	resp, err := g.client.Do(request)
	if err != nil {
		return GenerateResult{}, transportError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return GenerateResult{}, fmt.Errorf("%w: HTTP %d", ErrImagesAPI, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return GenerateResult{}, transportError(ctx, err)
	}
	var response struct {
		Data []struct {
			B64 string `json:"b64_json"`
		} `json:"data"`
		Usage *result.ImageUsage `json:"usage"`
		Error json.RawMessage    `json:"error"`
	}
	if len(data) > maxResponseBytes || json.Unmarshal(data, &response) != nil || len(response.Data) != 1 || (len(response.Error) > 0 && string(response.Error) != "null") {
		return GenerateResult{}, fmt.Errorf("%w: invalid image response", ErrImagesAPI)
	}
	raw, err := base64.StdEncoding.DecodeString(response.Data[0].B64)
	if err != nil || !validPNG(raw) {
		return GenerateResult{}, fmt.Errorf("%w: expected one valid base64 PNG", ErrImagesAPI)
	}
	if ctx.Err() != nil {
		return GenerateResult{}, fmt.Errorf("%w: %w", ErrImagesAPI, ctx.Err())
	}
	path := filepath.Join(g.outputDir, "imgen-"+rand.Text()+".png")
	if _, err = file.Write(raw); err != nil || file.Close() != nil || os.Rename(tmp, path) != nil {
		return GenerateResult{}, fmt.Errorf("%w: cannot save image", ErrImagesAPI)
	}
	return GenerateResult{Path: path, URI: (&url.URL{Scheme: "file", Path: path}).String(), Usage: response.Usage}, nil
}

func transportError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %w", ErrImagesAPI, ctx.Err())
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w, billing unknown", ErrImagesAPI, context.DeadlineExceeded)
	}
	return fmt.Errorf("%w: transport failure, billing unknown", ErrImagesAPI)
}

func validPNG(raw []byte) bool {
	return decodePNG(raw) != nil
}

// Bound the decoded size and verify the full PNG, including compressed data.
func decodePNG(raw []byte) image.Image {
	if len(raw) == 0 || len(raw) > maxImageBytes {
		return nil
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	return img
}

func (g *ImagesAPI) body(req GenerateRequest) ([]byte, string, error) {
	fields := map[string]any{"prompt": req.Prompt, "model": g.options.Model, "n": 1, "output_format": "png"}
	if g.options.Size != "" {
		fields["size"] = g.options.Size
	}
	if g.options.Quality != "" {
		fields["quality"] = g.options.Quality
	}
	if req.Mask != "" && len(req.Images) != 1 {
		return nil, "", fmt.Errorf("%w: mask requires exactly one image", ErrImagesAPI)
	}
	if len(req.Images) == 0 {
		body, err := json.Marshal(fields)
		return body, "application/json", err
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := w.WriteField(k, fmt.Sprint(v)); err != nil {
			return nil, "", fmt.Errorf("%w: cannot encode fields", ErrImagesAPI)
		}
	}
	name := "image"
	if len(req.Images) > 1 {
		name = "image[]"
	}
	files := req.Images
	if req.Mask != "" {
		files = []string{req.Images[0], req.Mask}
	}
	var bounds image.Rectangle
	for i, p := range files {
		data, err := g.readImage(p, maxImageBytes-buf.Len())
		if err != nil {
			return nil, "", err
		}
		if req.Mask != "" {
			img := decodePNG(data)
			if img == nil {
				return nil, "", fmt.Errorf("%w: masked edits require valid PNGs within the pixel limit", ErrImagesAPI)
			}
			if i == 0 {
				bounds = img.Bounds()
			} else {
				name = "mask"
				if img.Bounds() != bounds {
					return nil, "", fmt.Errorf("%w: mask dimensions must match the input image", ErrImagesAPI)
				}
				if !hasTransparentPixel(img) {
					return nil, "", fmt.Errorf("%w: mask needs a fully transparent edit region", ErrImagesAPI)
				}
			}
		}
		media := http.DetectContentType(data)
		var ext string
		switch media {
		case "image/png":
			ext = "png"
		case "image/jpeg":
			ext = "jpg"
		case "image/webp":
			ext = "webp"
		default:
			return nil, "", fmt.Errorf("%w: expected PNG, JPEG or WebP input", ErrImagesAPI)
		}
		header := make(textproto.MIMEHeader)
		header.Set("Content-Type", media)
		header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="input-%d.%s"`, name, i+1, ext))
		part, err := w.CreatePart(header)
		if err != nil {
			return nil, "", fmt.Errorf("%w: cannot encode image", ErrImagesAPI)
		}
		if _, err = part.Write(data); err != nil {
			return nil, "", fmt.Errorf("%w: cannot encode image", ErrImagesAPI)
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", fmt.Errorf("%w: cannot encode edit", ErrImagesAPI)
	}
	return buf.Bytes(), w.FormDataContentType(), nil
}

// A gray or white mask without transparent pixels leaves nothing to edit.
func hasTransparentPixel(img image.Image) bool {
	rgba, ok := img.(image.RGBA64Image)
	if !ok {
		return false
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if rgba.RGBA64At(x, y).A == 0 {
				return true
			}
		}
	}
	return false
}

func (g *ImagesAPI) readImage(path string, limit int) ([]byte, error) {
	invalid := fmt.Errorf("%w: invalid or oversized local image", ErrImagesAPI)
	if g.inputDir != "" {
		// Service paths must stay under the staging root, including through symlinks.
		if filepath.IsAbs(path) {
			root, err := filepath.Abs(g.inputDir)
			if err != nil {
				return nil, invalid
			}
			path, err = filepath.Rel(root, path)
			if err != nil {
				return nil, invalid
			}
		}
		if !filepath.IsLocal(path) {
			return nil, invalid
		}
		root, err := os.OpenRoot(g.inputDir)
		if err != nil {
			return nil, invalid
		}
		defer root.Close()
		return readRegularImage(root.FS(), path, limit)
	}
	return readRegularImage(os.DirFS(filepath.Dir(path)), filepath.Base(path), limit)
}

func readRegularImage(root fs.FS, path string, limit int) ([]byte, error) {
	invalid := fmt.Errorf("%w: invalid or oversized local image", ErrImagesAPI)
	path = filepath.ToSlash(path)
	stat, err := fs.Stat(root, path)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() > int64(limit) {
		return nil, invalid
	}
	f, err := root.Open(path)
	if err != nil {
		return nil, invalid
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > int64(limit) {
		return nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil || len(data) > limit {
		return nil, invalid
	}
	return data, nil
}
