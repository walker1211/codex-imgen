package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	maxSyncCount       = 1000
	maxSyncConcurrency = 32
)

// Zero means omitted for direct engine callers. Explicit CLI values must be positive.
func validateSyncLimits(count, concurrency int) error {
	if count < 0 || count > maxSyncCount {
		return fmt.Errorf("--count must be between 1 and %d for sync generation", maxSyncCount)
	}
	if concurrency < 0 || concurrency > maxSyncConcurrency {
		return fmt.Errorf("--concurrency must be between 1 and %d for sync generation", maxSyncConcurrency)
	}
	return nil
}

// flag includes the rejected argument in parse errors. Keep our own
// validation diagnostics separately so only fixed messages reach the CLI.
type commandFlags struct {
	*flag.FlagSet
	validationErr error
}

func newCommandFlags(name string) *commandFlags {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return &commandFlags{FlagSet: fs}
}

func (fs *commandFlags) validate(name string, set func(string) error) {
	fs.Func(name, "", func(value string) error {
		fs.validationErr = set(value)
		return fs.validationErr
	})
}

func (fs *commandFlags) Parse(args []string) error {
	err := fs.FlagSet.Parse(args)
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return err
	}
	if fs.validationErr != nil {
		return fs.validationErr
	}
	return errors.New("invalid command flags")
}

func inputFlags(fs *commandFlags, cmd *Command) {
	// Check every occurrence so a later override cannot hide an invalid batch.
	checkLimits := func() error {
		if cmd.Name == "run" {
			return validateSyncLimits(cmd.Count, cmd.Concurrency)
		}
		return nil
	}
	fs.validate("image", func(value string) error {
		if strings.TrimSpace(value) == "" {
			return errors.New("expected a non-empty image path")
		}
		cmd.Images = append(cmd.Images, value)
		return nil
	})
	cmd.Count = 1
	fs.validate("count", func(value string) error {
		n, err := strconv.ParseInt(value, 0, strconv.IntSize)
		if err != nil || n <= 0 {
			return errors.New("--count must be positive")
		}
		cmd.Count = int(n)
		return checkLimits()
	})
	fs.validate("concurrency", func(value string) error {
		n, err := strconv.ParseInt(value, 0, strconv.IntSize)
		if err != nil {
			return errors.New("invalid command flags")
		}
		if n <= 0 {
			return errors.New("--concurrency must be positive")
		}
		cmd.Concurrency = int(n)
		return checkLimits()
	})
}

var ErrHelp = flag.ErrHelp

type Command struct {
	Backend         string
	ImageModel      string
	Quality         string
	Size            string
	Name            string
	Prompt          string
	Images          []string
	Mask            string
	Count           int
	Concurrency     int
	JobID           string
	DoctorTarget    string
	AdoptLegacyJobs bool
	JSON            bool
}

func ParseCommand(args []string) (Command, error) {
	if len(args) == 0 || args[0] == "help" {
		return Command{}, ErrHelp
	}
	switch args[0] {
	case "serve":
		return parseServe(args[1:])
	case "submit":
		return parseSubmit(args[1:])
	case "status", "get", "cancel":
		return parseJobCommand(args[0], args[1:])
	case "list":
		return Command{Name: "list"}, nil
	case "doctor":
		return parseDoctor(args[1:])
	default:
		return parseRun(args)
	}
}

func generationFlags(fs *commandFlags, cmd *Command) {
	fs.StringVar(&cmd.Backend, "backend", "", "")
	fs.StringVar(&cmd.ImageModel, "image-model", "", "")
	fs.StringVar(&cmd.Quality, "quality", "", "")
	fs.StringVar(&cmd.Size, "size", "", "")
}

func parseServe(args []string) (Command, error) {
	fs := newCommandFlags("serve")
	var cmd Command
	cmd.Name = "serve"
	fs.BoolVar(&cmd.AdoptLegacyJobs, "adopt-legacy-jobs", false, "")
	generationFlags(fs, &cmd)
	if err := fs.Parse(args); err != nil {
		return Command{}, err
	}
	return cmd, nil
}

func parseSubmit(args []string) (Command, error) {
	fs := newCommandFlags("submit")
	cmd := Command{Name: "submit"}
	inputFlags(fs, &cmd)
	fs.BoolVar(&cmd.JSON, "json", false, "")
	if err := fs.parsePrompt(args, &cmd); err != nil {
		return Command{}, err
	}
	return cmd, nil
}

func (fs *commandFlags) parsePrompt(args []string, cmd *Command) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("expected exactly one prompt argument")
	}
	if strings.TrimSpace(fs.Arg(0)) == "" {
		return errors.New("prompt is required")
	}
	cmd.Prompt = fs.Arg(0)
	return nil
}

func parseRun(args []string) (Command, error) {
	fs := newCommandFlags("run")
	cmd := Command{Name: "run", Concurrency: 2}
	generationFlags(fs, &cmd)
	fs.validate("mask", func(value string) error {
		if strings.TrimSpace(value) == "" || cmd.Mask != "" {
			return errors.New("expected one non-empty mask path")
		}
		cmd.Mask = value
		return nil
	})
	inputFlags(fs, &cmd)
	fs.BoolVar(&cmd.JSON, "json", false, "")
	if err := fs.parsePrompt(args, &cmd); err != nil {
		return Command{}, err
	}
	if cmd.Mask != "" && (len(cmd.Images) != 1 || cmd.Count != 1) {
		return Command{}, errors.New("--mask requires exactly one --image and one output")
	}
	return cmd, nil
}

func parseJobCommand(name string, args []string) (Command, error) {
	fs := newCommandFlags(name)
	cmd := Command{Name: name}
	fs.BoolVar(&cmd.JSON, "json", false, "")
	if err := fs.Parse(args); err != nil {
		return Command{}, err
	}
	if fs.NArg() != 1 {
		return Command{}, errors.New("expected exactly one job id argument")
	}
	cmd.JobID = fs.Arg(0)
	return cmd, nil
}

func parseDoctor(args []string) (Command, error) {
	fs := newCommandFlags("doctor")
	cmd := Command{Name: "doctor"}
	if err := fs.Parse(args); err != nil {
		return Command{}, err
	}
	if fs.NArg() != 1 {
		return Command{}, errors.New("expected exactly one doctor target argument")
	}
	cmd.DoctorTarget = fs.Arg(0)
	if cmd.DoctorTarget != "openclaw" {
		return Command{}, errors.New("unknown doctor target")
	}
	return cmd, nil
}

func UsageText() string {
	return fmt.Sprintf(`Usage: imgen [flags] "prompt"
       imgen submit [flags] "prompt"
       imgen serve [backend flags] [--adopt-legacy-jobs]
       imgen status <job-id>
       imgen get <job-id>
       imgen list
       imgen cancel <job-id>
       imgen doctor openclaw

Backend flags (run and serve):
  --backend name       built_in_codex (default), openai, relay
  --image-model name   Images API model, separate from the Codex agent model
  --quality value      API image quality, subject to provider support
  --size WxH           API image dimensions or auto

Flags:
  --adopt-legacy-jobs  serve only, once after stopping an older unlocked service
  --count int          positive image count (default 1, sync max %d)
  --concurrency int    positive per-job limit (sync default 2, sync max %d)
                       submit uses server limits and defaults to server concurrency
  --image path         local reference image path, repeatable
  --mask path          transparent PNG matching one PNG input (sync openai/relay, one output)
  --json               output JSON instead of plain text
  -h, --help, help     show this help text (use -- help for a literal prompt)
`, maxSyncCount, maxSyncConcurrency)
}
