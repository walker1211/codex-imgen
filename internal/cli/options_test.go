package cli

import (
	"bytes"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
)

func TestSyncLimitsBeforeDispatch(t *testing.T) {
	maxInt := strconv.Itoa(math.MaxInt)
	for _, args := range [][]string{
		{"--count", maxInt, "draw"},
		{"--count=1001", "--count=1", "draw"},
		{"--concurrency", maxInt, "draw"},
		{"--concurrency=33", "--concurrency=1", "draw"},
	} {
		assertRejectedBeforeDispatch(t, args)
	}
	cmd, err := ParseCommand([]string{"--count=1000", "--concurrency=32", "draw"})
	if err != nil || cmd.Count != 1000 || cmd.Concurrency != 32 {
		t.Fatalf("sync boundary rejected: %v", err)
	}
	cmd, err = ParseCommand([]string{"submit", "--count=1001", "--concurrency=33", "draw"})
	if err != nil || cmd.Count != 1001 || cmd.Concurrency != 33 {
		t.Fatalf("submit limits must remain server-controlled: %v", err)
	}
	if help := UsageText(); !strings.Contains(help, "sync max 1000") || !strings.Contains(help, "sync max 32") {
		t.Error("missing sync limits in help")
	}
}

func TestParseOptionsSubmitCommand(t *testing.T) {
	cmd, err := ParseCommand([]string{"submit", "--count", "4", "--concurrency", "2", "draw a dragon"})
	if err != nil {
		t.Fatalf("ParseCommand returned error: %v", err)
	}

	if cmd.Name != "submit" {
		t.Fatalf("name = %q", cmd.Name)
	}
	if cmd.Prompt != "draw a dragon" {
		t.Fatalf("prompt = %q", cmd.Prompt)
	}
	if cmd.Count != 4 {
		t.Fatalf("count = %d", cmd.Count)
	}
	if cmd.Concurrency != 2 {
		t.Fatalf("concurrency = %d", cmd.Concurrency)
	}
}

func TestParseOptionsRunCommandWithImages(t *testing.T) {
	cmd, err := ParseCommand([]string{"--image", "./1.png", "--image", "./2.png", "draw a dragon"})
	if err != nil {
		t.Fatalf("ParseCommand returned error: %v", err)
	}
	if cmd.Name != "run" {
		t.Fatalf("name = %q", cmd.Name)
	}
	if len(cmd.Images) != 2 {
		t.Fatalf("images = %v", cmd.Images)
	}
	if cmd.Images[0] != "./1.png" || cmd.Images[1] != "./2.png" {
		t.Fatalf("images = %v", cmd.Images)
	}
	if cmd.Prompt != "draw a dragon" {
		t.Fatalf("prompt = %q", cmd.Prompt)
	}
}

func TestPromptCanContainHelp(t *testing.T) {
	for _, args := range [][]string{{"--", "help"}, {"--", "--help"}, {"submit", "help"}, {"draw a help icon"}} {
		cmd, err := ParseCommand(args)
		if err != nil || cmd.Prompt != args[len(args)-1] {
			t.Errorf("literal prompt rejected for %q", args)
		}
	}
}

func TestParseOptionsSubmitCommandWithImages(t *testing.T) {
	cmd, err := ParseCommand([]string{"submit", "--image", "./1.png", "--image", "./2.png", "draw a dragon"})
	if err != nil {
		t.Fatalf("ParseCommand returned error: %v", err)
	}
	if cmd.Name != "submit" {
		t.Fatalf("name = %q", cmd.Name)
	}
	if len(cmd.Images) != 2 {
		t.Fatalf("images = %v", cmd.Images)
	}
}

func TestParseOptionsDoctorOpenClaw(t *testing.T) {
	cmd, err := ParseCommand([]string{"doctor", "openclaw"})
	if err != nil {
		t.Fatalf("ParseCommand returned error: %v", err)
	}
	if cmd.Name != "doctor" {
		t.Fatalf("name = %q", cmd.Name)
	}
	if cmd.DoctorTarget != "openclaw" {
		t.Fatalf("doctor target = %q", cmd.DoctorTarget)
	}
}

func TestParseOptionsDoctorRequiresTarget(t *testing.T) {
	if _, err := ParseCommand([]string{"doctor"}); err == nil {
		t.Fatal("expected error")
	}
}

func TestParseOptionsDoctorRejectsUnknownTarget(t *testing.T) {
	if _, err := ParseCommand([]string{"doctor", "telegram"}); err == nil {
		t.Fatal("expected error")
	}
}

func TestMaskOnlyForOneSynchronousEdit(t *testing.T) {
	for _, args := range [][]string{
		{"--mask", "m.png", "draw"},
		{"--image", "a.png", "--mask=", "draw"},
		{"--image", "a.png", "--mask", "m.png", "--mask", "m.png", "draw"},
		{"--image", "a.png", "--image", "b.png", "--mask", "m.png", "draw"},
		{"--image", "a.png", "--mask", "m.png", "--count", "2", "draw"},
		{"submit", "--image", "a.png", "--mask", "m.png", "draw"},
		{"serve", "--mask", "m.png"},
	} {
		if _, err := ParseCommand(args); err == nil {
			t.Errorf("accepted invalid masked edit %q", args)
		}
	}
}

func TestLegacyAdoptionRequiresExplicitServeFlag(t *testing.T) {
	plain, err := ParseCommand([]string{"serve"})
	if err != nil || plain.AdoptLegacyJobs {
		t.Fatal("legacy adoption enabled by default")
	}
	upgrade, err := ParseCommand([]string{"serve", "--adopt-legacy-jobs"})
	if err != nil || !upgrade.AdoptLegacyJobs {
		t.Fatal("missing explicit adoption")
	}
	if _, err := ParseCommand([]string{"--adopt-legacy-jobs", "test"}); err == nil {
		t.Fatal("adoption accepted outside serve")
	}
}

func TestCommandFlagErrorsHideArgumentValues(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--count", "private-value", "test"}, "--count must be positive"},
		{[]string{"submit", "--count=private-value", "test"}, "--count must be positive"},
		{[]string{"--image=", "test"}, "expected a non-empty image path"},
		{[]string{"--mask=one", "--mask=private-value", "test"}, "expected one non-empty mask path"},
		{[]string{"serve", "--adopt-legacy-jobs=private-value"}, "invalid command flags"},
		{[]string{"submit", "--concurrency=private-value", "test"}, "invalid command flags"},
		{[]string{"get", "--json=private-value", "job"}, "invalid command flags"},
		{[]string{"doctor", "--private-flag"}, "invalid command flags"},
		{[]string{"---private-value"}, "invalid command flags"},
	} {
		var out, errOut bytes.Buffer
		app := App{Stdout: &out, Stderr: &errOut}
		if app.Run(t.Context(), tc.args) != 1 || out.Len() != 0 || errOut.String() != tc.want+"\n" {
			t.Errorf("expected only fixed diagnostic %q", tc.want)
		}
	}
	for _, args := range [][]string{{"-h"}, {"--help"}, {"submit", "--help"}, {"serve", "-h"}, {"get", "--help"}, {"doctor", "--help"}} {
		if _, err := ParseCommand(args); !errors.Is(err, ErrHelp) {
			t.Error("help no longer works")
		}
	}
}
