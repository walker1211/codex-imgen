package cli

import (
	"errors"
	"flag"
	"io"
	"strings"
)

type imageFlags []string

func (f *imageFlags) String() string { return strings.Join(*f, ",") }

func (f *imageFlags) Set(value string) error {
	*f = append(*f, value)
	return nil
}

var ErrHelp = flag.ErrHelp

type Command struct {
	Backend      string
	ImageModel   string
	Quality      string
	Size         string
	Name         string
	Prompt       string
	Images       []string
	Mask         string
	Count        int
	Concurrency  int
	JobID        string
	DoctorTarget string
	JSON         bool
}

func ParseCommand(args []string) (Command, error) {
	if len(args) == 0 {
		return Command{Name: "run", Count: 1, Concurrency: 2}, nil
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

func generationFlags(fs *flag.FlagSet, cmd *Command) {
	fs.StringVar(&cmd.Backend, "backend", "", "")
	fs.StringVar(&cmd.ImageModel, "image-model", "", "")
	fs.StringVar(&cmd.Quality, "quality", "", "")
	fs.StringVar(&cmd.Size, "size", "", "")
}

func parseServe(args []string) (Command, error) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var cmd Command
	cmd.Name = "serve"
	generationFlags(fs, &cmd)
	if err := fs.Parse(args); err != nil {
		return Command{}, err
	}
	return cmd, nil
}

func parseSubmit(args []string) (Command, error) {
	fs := flag.NewFlagSet("submit", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cmd := Command{Name: "submit", Count: 1, Concurrency: 2}
	fs.IntVar(&cmd.Count, "count", 1, "")
	fs.IntVar(&cmd.Concurrency, "concurrency", 2, "")
	fs.BoolVar(&cmd.JSON, "json", false, "")
	fs.Var((*imageFlags)(&cmd.Images), "image", "")
	if err := fs.Parse(args); err != nil {
		return Command{}, err
	}
	if fs.NArg() != 1 {
		return Command{}, errors.New("expected exactly one prompt argument")
	}
	cmd.Prompt = fs.Arg(0)
	return cmd, nil
}

func parseRun(args []string) (Command, error) {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cmd := Command{Name: "run", Count: 1, Concurrency: 2}
	generationFlags(fs, &cmd)
	fs.Func("mask", "", func(value string) error {
		if strings.TrimSpace(value) == "" || cmd.Mask != "" {
			return errors.New("expected one non-empty mask path")
		}
		cmd.Mask = value
		return nil
	})
	fs.IntVar(&cmd.Count, "count", 1, "")
	fs.IntVar(&cmd.Concurrency, "concurrency", 2, "")
	fs.BoolVar(&cmd.JSON, "json", false, "")
	fs.Var((*imageFlags)(&cmd.Images), "image", "")
	if err := fs.Parse(args); err != nil {
		return Command{}, err
	}
	if fs.NArg() != 1 {
		return Command{}, errors.New("expected exactly one prompt argument")
	}
	if cmd.Mask != "" && (len(cmd.Images) != 1 || cmd.Count != 1) {
		return Command{}, errors.New("--mask requires exactly one --image and one output")
	}
	cmd.Prompt = fs.Arg(0)
	return cmd, nil
}

func parseJobCommand(name string, args []string) (Command, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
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
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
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
	return strings.TrimSpace(`Usage: imgen [flags] "prompt"
       imgen submit [flags] "prompt"
       imgen serve [backend flags]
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
  --count int          target image count
  --concurrency int    per-job max concurrency
  --image path         local reference image path, repeatable
  --mask path          transparent PNG matching one PNG input (sync openai/relay, one output)
  --json               output JSON instead of plain text
  --help               show this help text
`) + "\n"
}
