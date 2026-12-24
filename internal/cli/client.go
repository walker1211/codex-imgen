package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	api "github.com/walker1211/codex-imgen/internal/api"
	"github.com/walker1211/codex-imgen/internal/backend"
	"github.com/walker1211/codex-imgen/internal/files"
)

type Client struct {
	ServiceAuth   string
	BaseURL       string
	ImageInputDir string
}

func (c Client) apiClient() api.Client {
	return api.Client{BaseURL: c.BaseURL, ServiceAuth: c.ServiceAuth}
}

func (c Client) CreateJob(ctx context.Context, prompt string, images []string, count int, concurrency int) (api.CreateJobResult, error) {
	stagedImages, rollback, err := c.stageImages(ctx, images)
	if err != nil {
		if ctx.Err() != nil {
			return api.CreateJobResult{}, ctx.Err()
		}
		return api.CreateJobResult{}, errors.New("image staging failed")
	}
	job, err := c.apiClient().CreateJob(ctx, api.CreateJobRequest{
		Prompt:      prompt,
		Images:      stagedImages,
		Count:       count,
		Concurrency: concurrency,
	})
	if api.RequestRejected(err) {
		rollback()
	}
	return job, err
}

func (c Client) stageImages(ctx context.Context, images []string) ([]string, func(), error) {
	for _, image := range images {
		if strings.TrimSpace(image) == "" {
			return nil, nil, errors.New("expected a non-empty image path")
		}
	}
	if strings.TrimSpace(c.ImageInputDir) == "" || len(images) == 0 {
		return images, func() {}, nil
	}
	refs, err := openStageInputs(ctx, images)
	if err != nil {
		return nil, nil, err
	}
	defer closeStageInputs(refs)
	if err := os.MkdirAll(c.ImageInputDir, 0o700); err != nil {
		return nil, nil, err
	}
	c.ImageInputDir, err = files.ResolveDirectory(c.ImageInputDir)
	if err != nil {
		return nil, nil, err
	}
	// Retain the physical directory and original identity of each new file
	// until the server has accepted the request or its outcome is unknown.
	snapshots := make([]stagedImage, 0, len(images))
	rollback := func() {
		for _, info := range snapshots {
			c.discardSnapshot(info)
		}
	}
	staged := make([]string, 0, len(images))
	for _, src := range refs {
		if err := ctx.Err(); err != nil {
			rollback()
			return nil, nil, err
		}
		info, err := c.stageImage(src)
		if err != nil {
			rollback()
			return nil, nil, err
		}
		snapshots = append(snapshots, info)
		staged = append(staged, info.Name())
	}
	if err := ctx.Err(); err != nil {
		rollback()
		return nil, nil, err
	}
	return staged, rollback, nil
}

// Acquire the entire set before copying a potentially large first image.
func openStageInputs(ctx context.Context, images []string) ([]*os.File, error) {
	refs := make([]*os.File, 0, len(images))
	for _, path := range images {
		if err := ctx.Err(); err != nil {
			closeStageInputs(refs)
			return nil, err
		}
		f, err := backend.OpenReference(strings.TrimSpace(path))
		if err != nil {
			closeStageInputs(refs)
			return nil, err
		}
		refs = append(refs, f)
	}
	return refs, nil
}

func closeStageInputs(refs []*os.File) {
	for _, f := range refs {
		_ = f.Close()
	}
}

type stagedImage struct {
	os.FileInfo
	directory os.FileInfo
	digest    string
}

func (c Client) stageImage(src *os.File) (stagedImage, error) {
	// Never reuse a staging path. Earlier jobs may open their inputs long
	// after submit returns, even when a later submit uses the same source.
	parent, err := files.DirectoryIdentity(c.ImageInputDir)
	if err != nil {
		return stagedImage{}, errors.New("image staging directory unavailable")
	}
	snapshot, err := os.CreateTemp(c.ImageInputDir, "input-*"+filepath.Ext(src.Name()))
	if err != nil {
		return stagedImage{}, err
	}
	_, digest, copyErr := files.CopySnapshot(snapshot, src)
	info, statErr := snapshot.Stat()
	closeErr := snapshot.Close()
	staged := stagedImage{info, parent, digest}
	if err := errors.Join(copyErr, statErr, closeErr); err != nil {
		if info != nil {
			c.discardSnapshot(staged)
		}
		return stagedImage{}, err
	}
	return staged, nil
}

func (c Client) discardSnapshot(info stagedImage) {
	files.RemoveFrom(c.ImageInputDir, info.directory, info.FileInfo, info.digest)
}

func (c Client) GetJob(ctx context.Context, jobID string) (api.JobStatus, error) {
	return c.apiClient().GetJob(ctx, jobID)
}

func (c Client) ListJobs(ctx context.Context, limit int) ([]api.JobSummary, error) {
	return c.apiClient().ListJobs(ctx, limit)
}

func (c Client) CancelJob(ctx context.Context, jobID string) error {
	return c.apiClient().CancelJob(ctx, jobID)
}
