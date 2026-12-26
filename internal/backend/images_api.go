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
	"io"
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
	"github.com/walker1211/codex-imgen/internal/files"
	"github.com/walker1211/codex-imgen/internal/parser"
	"github.com/walker1211/codex-imgen/internal/result"
)

const (
	maxImageBytes    = files.MaxImageBytes
	maxResponseBytes = 48 << 20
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

// Validate every occurrence at both levels, even if a later duplicate
// claims success. Some compatible endpoints omit status and error.
type responseState struct {
	Status responseStatus `json:"status"`
	Error  responseError  `json:"error"`
}

type responseStatus struct{}
type responseError struct{}

// encoding/json can reuse an earlier slice element or ignore a later null.
// A duplicate data or b64_json makes the image itself ambiguous.
type imageField[T any] struct {
	seen  bool
	value T
}

func (f *imageField[T]) UnmarshalJSON(raw []byte) error {
	if f.seen {
		return ErrImagesAPI
	}
	f.seen = true
	return json.Unmarshal(raw, &f.value)
}

type responseImage struct {
	responseState
	B64 imageField[string] `json:"b64_json"`
}

type responseUsage struct {
	seen  bool
	value *result.ImageUsage
}

func (u *responseUsage) UnmarshalJSON(raw []byte) error {
	if u.seen {
		u.value = nil // conflicting accounting must never overwrite a missing receipt
		return nil
	}
	u.seen = true
	u.value = result.ParseImageUsage(raw)
	return nil
}

func (*responseStatus) UnmarshalJSON(raw []byte) error {
	var value string
	if json.Unmarshal(raw, &value) == nil {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "completed", "succeeded", "success", "ok", "done":
			return nil
		}
	}
	return ErrImagesAPI
}

func (*responseError) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		return nil
	}
	return ErrImagesAPI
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
	return &ImagesAPI{base: u.String(), key: key, options: options, outputDir: outputDir, inputDir: inputDir,
		client: &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (g *ImagesAPI) Generate(ctx context.Context, req GenerateRequest) (GenerateResult, error) {
	if err := ctx.Err(); err != nil {
		return GenerateResult{}, fmt.Errorf("%w: %w", ErrImagesAPI, err)
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return GenerateResult{}, fmt.Errorf("%w: prompt required", ErrImagesAPI)
	}
	ctx, release := WithDeliveryBatch(ctx)
	defer release()
	body, kind, err := g.body(ctx, req)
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
	batch := ctx.Value(deliveryBatchKey{}).(*deliveryBatch)
	target, err := batch.protect(g.outputDir, false)
	if err != nil {
		return GenerateResult{}, fmt.Errorf("%w: output directory unavailable", ErrImagesAPI)
	}
	output, err := target.reserveOutput()
	if err != nil {
		return GenerateResult{}, fmt.Errorf("%w: output unavailable", ErrImagesAPI)
	}
	defer output.release()
	if req.CheckStart != nil {
		if err := req.CheckStart(ctx); err != nil {
			return GenerateResult{}, fmt.Errorf("%w: %w", ErrImagesAPI, err)
		}
	}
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
		responseState
		Data  imageField[[]responseImage] `json:"data"`
		Usage responseUsage               `json:"usage"`
	}
	if len(data) > maxResponseBytes || json.Unmarshal(data, &response) != nil || len(response.Data.value) != 1 {
		return GenerateResult{}, fmt.Errorf("%w: invalid image response", ErrImagesAPI)
	}
	raw, err := base64.StdEncoding.DecodeString(response.Data.value[0].B64.value)
	if err != nil {
		return GenerateResult{}, fmt.Errorf("%w: invalid base64 image", ErrImagesAPI)
	}
	ext := files.ImageExtension(raw)
	if ext == "" {
		return GenerateResult{}, fmt.Errorf("%w: invalid or oversized image response", ErrImagesAPI)
	}
	if ctx.Err() != nil {
		return GenerateResult{}, fmt.Errorf("%w: %w", ErrImagesAPI, ctx.Err())
	}
	path, err := output.publish("imgen-"+rand.Text()+"-"+imageDigest(raw)+ext, raw)
	if err != nil {
		return GenerateResult{}, fmt.Errorf("%w: cannot save image", ErrImagesAPI)
	}
	return GenerateResult{Path: path, URI: parser.FileURI(path), Usage: response.Usage.value}, nil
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

func (g *ImagesAPI) body(ctx context.Context, req GenerateRequest) ([]byte, string, error) {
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
	inputs := req.Images
	if req.Mask != "" {
		inputs = []string{req.Images[0], req.Mask}
	}
	if err := g.protectInputs(ctx, inputs); err != nil {
		return nil, "", fmt.Errorf("%w: invalid local reference", ErrImagesAPI)
	}
	var bounds image.Rectangle
	for i, p := range inputs {
		data, err := g.readImage(ctx, p, maxImageBytes-buf.Len())
		if err != nil {
			return nil, "", err
		}
		ext := ".png"
		if req.Mask != "" {
			img := files.DecodePNG(data)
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
		} else if ext = files.ImageExtension(data); ext == "" {
			return nil, "", fmt.Errorf("%w: expected a valid PNG, JPEG or static WebP within the pixel limit", ErrImagesAPI)
		}
		header := make(textproto.MIMEHeader)
		header.Set("Content-Type", http.DetectContentType(data))
		header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="input-%d%s"`, name, i+1, ext))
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

func (g *ImagesAPI) serviceInput(path string) (string, error) {
	if filepath.IsAbs(path) {
		// Service jobs store physical absolute paths. In-process callers can
		// also pass a path prefixed with the configured directory spelling.
		if relative, ok := strings.CutPrefix(path, g.inputDir+string(os.PathSeparator)); ok {
			path = relative
		} else {
			root, err := files.ResolveDirectory(g.inputDir)
			if err != nil {
				return "", err
			}
			path, err = filepath.Rel(root, path)
			if err != nil {
				return "", err
			}
		}
	}
	if !filepath.IsLocal(path) {
		return "", errors.New("invalid reference")
	}
	return path, nil
}

func (g *ImagesAPI) protectInputs(ctx context.Context, images []string) error {
	batch, _ := ctx.Value(deliveryBatchKey{}).(*deliveryBatch)
	if batch == nil {
		return errors.New("missing delivery batch")
	}
	if g.inputDir == "" {
		return batch.protectReferences(ctx, "", images)
	}
	root, err := os.OpenRoot(g.inputDir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, image := range images {
		path, err := g.serviceInput(image)
		if err != nil {
			return err
		}
		if err := batch.pin(ctx, path, root); err != nil {
			return err
		}
	}
	return nil
}

// Use the pinned descriptor directly. Reopening a cleaned pathname can
// select a different file after a symlink or a rename. SectionReader keeps
// parallel requests from sharing a seek offset.
func (g *ImagesAPI) readImage(ctx context.Context, path string, limit int) ([]byte, error) {
	invalid := fmt.Errorf("%w: invalid or oversized local image", ErrImagesAPI)
	if g.inputDir != "" {
		var err error
		path, err = g.serviceInput(path)
		if err != nil {
			return nil, invalid
		}
	}
	batch, ok := ctx.Value(deliveryBatchKey{}).(*deliveryBatch)
	if !ok {
		return nil, invalid
	}
	ref := batch.reference(path)
	if ref == nil || ref.info.Size() <= 0 || ref.info.Size() > int64(limit) {
		return nil, invalid
	}
	data, err := io.ReadAll(io.NewSectionReader(ref.file, 0, ref.info.Size()))
	if err != nil || int64(len(data)) != ref.info.Size() {
		return nil, invalid
	}
	if !ref.unchanged() || imageDigest(data) != ref.digest {
		return nil, invalid
	}
	return data, nil
}
