package imageinit

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type fakeInspector struct {
	environment Environment
	err         error
}

func (f fakeInspector) Inspect(context.Context, Options) (Environment, error) {
	return f.environment, f.err
}

type fakeRunner struct {
	commands []Command
	output   map[string][]byte
	failName string
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.commands = append(f.commands, Command{Name: name, Args: args})
	if name == f.failName {
		return nil, errors.New("测试失败")
	}
	return f.output[name], nil
}

func validOptions() Options {
	return Options{
		DataRoot:  "/var/lib/teslabox",
		ImagePath: "/var/lib/teslabox/images/teslacam.img",
		SizeBytes: 96_000_000_000,
		Label:     "TESLACAM",
	}
}

func validEnvironment() Environment {
	return Environment{
		DataRoot:   "/var/lib/teslabox",
		ImagePath:  "/var/lib/teslabox/images/teslacam.img",
		FileSystem: "xfs",
		Reflink:    true,
		TotalBytes: 123_922_808_832,
		FreeBytes:  123_000_000_000,
	}
}

func TestRunDryRunPlansRawExFATVolume(t *testing.T) {
	runner := &fakeRunner{}
	result, err := New(fakeInspector{environment: validEnvironment()}, runner).Run(t.Context(), validOptions())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.WasExecuted {
		t.Fatal("Run() WasExecuted = true, want false")
	}
	if len(runner.commands) != 0 {
		t.Fatalf("dry-run executed %d commands", len(runner.commands))
	}
	want := Command{Name: "truncate", Args: []string{"--size", "96000000000", "--", "/var/lib/teslabox/images/teslacam.img"}}
	if !reflect.DeepEqual(result.Commands[0], want) {
		t.Fatalf("first command = %#v, want %#v", result.Commands[0], want)
	}
	if got := result.Commands[2]; got.Name != "losetup" || !slices.Contains(got.Args, "--find") || slices.Contains(got.Args, "--partscan") {
		t.Fatalf("raw volume losetup = %#v, must not request partition scan", got)
	}
	if got := result.Commands[3]; got.Name != "mkfs.exfat" || !slices.Contains(got.Args, "<loop-device>") {
		t.Fatalf("mkfs command = %#v", got)
	}
	if result.Layout.TeslaCamBytes != 96_000_000_000 || result.Layout.MusicBytes != 0 {
		t.Fatalf("layout = %#v", result.Layout)
	}
}

func TestBuildPlanIncludesTeslaCamDirectories(t *testing.T) {
	commands := buildPlan("/var/lib/teslabox/images/teslacam.img", validOptions(), Layout{TeslaCamBytes: 96_000_000_000})
	joined := ""
	for _, command := range commands {
		joined += command.Name + " " + strings.Join(command.Args, " ") + "\n"
	}
	for _, directory := range []string{"TeslaCam", "TeslaCam/RecentClips", "TeslaCam/SavedClips", "TeslaCam/SentryClips", "TeslaCam/EncryptedClips"} {
		if !strings.Contains(joined, directory) {
			t.Fatalf("buildPlan() missing %s: %s", directory, joined)
		}
	}
}

func TestRunRejectsMusicPartition(t *testing.T) {
	options := validOptions()
	options.MusicEnabled = true
	_, err := New(fakeInspector{environment: validEnvironment()}, &fakeRunner{}).Run(t.Context(), options)
	if err == nil || !strings.Contains(err.Error(), "不支持音乐分区") {
		t.Fatalf("Run() error = %v, want music rejection", err)
	}
}

func TestRunRejectsMismatchedWritableCapacity(t *testing.T) {
	options := validOptions()
	options.WritableBytes = 80_000_000_000
	_, err := New(fakeInspector{environment: validEnvironment()}, &fakeRunner{}).Run(t.Context(), options)
	if err == nil || !strings.Contains(err.Error(), "必须等于 size-bytes") {
		t.Fatalf("Run() error = %v, want capacity equality error", err)
	}
}

func TestRunRejectsMissingPreallocationToolBeforeCreatingImage(t *testing.T) {
	options := validOptions()
	options.Execute = true
	runner := &fakeRunner{}
	initializer := New(fakeInspector{environment: validEnvironment()}, runner)
	initializer.lookPath = func(name string) (string, error) {
		if strings.HasSuffix(name, "fallocate") {
			return "", errors.New("not found")
		}
		return name, nil
	}
	_, err := initializer.Run(t.Context(), options)
	if err == nil || !strings.Contains(err.Error(), "util-linux") {
		t.Fatalf("Run() error = %v, want util-linux guidance", err)
	}
	if len(runner.commands) != 0 {
		t.Fatalf("missing preallocation tool must fail before disk commands: %#v", runner.commands)
	}
}

func TestRunRejectsMissingExFATCheckerBeforeCreatingImage(t *testing.T) {
	options := validOptions()
	options.Execute = true
	runner := &fakeRunner{}
	initializer := New(fakeInspector{environment: validEnvironment()}, runner)
	initializer.lookPath = func(name string) (string, error) {
		if strings.HasSuffix(name, "fsck.exfat") {
			return "", errors.New("not found")
		}
		return name, nil
	}
	_, err := initializer.Run(t.Context(), options)
	if err == nil || !strings.Contains(err.Error(), "exfatprogs") {
		t.Fatalf("Run() error = %v, want exfatprogs guidance", err)
	}
	if len(runner.commands) != 0 {
		t.Fatalf("missing fsck tool must fail before disk commands: %#v", runner.commands)
	}
}

func TestRunRejectsFreeSpaceThatCannotFullyAllocateImage(t *testing.T) {
	environment := validEnvironment()
	environment.FreeBytes = 100_000_000_000
	_, err := New(fakeInspector{environment: environment}, &fakeRunner{}).Run(t.Context(), validOptions())
	if err == nil || !strings.Contains(err.Error(), "完整预分配") {
		t.Fatalf("Run() error = %v, want preallocation reserve error", err)
	}
}

func TestPlanLayout(t *testing.T) {
	t.Parallel()
	layout, err := PlanLayout(96_000_000_000, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if layout.TeslaCamBytes != 96_000_000_000 || layout.MusicBytes != 0 {
		t.Fatalf("layout = %#v", layout)
	}
	if _, err := PlanLayout(40_000_000_000, true, 80); err == nil {
		t.Fatal("PlanLayout() error = nil, want music rejection")
	}
	if _, err := PlanLayout(31_000_000_000, false, 0); err == nil {
		t.Fatal("PlanLayout() error = nil, want minimum size error")
	}
}

func TestRunRejectsUnsafeEnvironment(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Environment)
	}{
		{name: "unsupported fs", mutate: func(e *Environment) { e.FileSystem = "exfat" }},
		{name: "image exists", mutate: func(e *Environment) { e.ImageExists = true }},
		{name: "insufficient reserve", mutate: func(e *Environment) { e.TotalBytes = 100_000_000_000 }},
		{name: "insufficient free", mutate: func(e *Environment) { e.FreeBytes = 1_000_000_000 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			environment := validEnvironment()
			tt.mutate(&environment)
			_, err := New(fakeInspector{environment: environment}, &fakeRunner{}).Run(t.Context(), validOptions())
			if err == nil {
				t.Fatal("Run() error = nil, want validation error")
			}
		})
	}
}

func TestRunAcceptsExt4WithoutReflink(t *testing.T) {
	environment := validEnvironment()
	environment.FileSystem = "ext4"
	environment.Reflink = false
	result, err := New(fakeInspector{environment: environment}, &fakeRunner{}).Run(t.Context(), validOptions())
	if err != nil {
		t.Fatalf("Run() error = %v, want ext4 to be accepted", err)
	}
	if result.WasExecuted {
		t.Fatal("Run() WasExecuted = true, want false")
	}
}

func TestRunRejectsPathOutsideDataRoot(t *testing.T) {
	options := validOptions()
	options.ImagePath = "/var/lib/teslabox-other/teslacam.img"
	_, err := New(fakeInspector{}, &fakeRunner{}).Run(t.Context(), options)
	if err == nil {
		t.Fatal("Run() error = nil, want path boundary error")
	}
}

func TestParseStatFS(t *testing.T) {
	blockSize, totalBlocks, freeBlocks, err := parseStatFS("4096:30254592:30000000\n")
	if err != nil {
		t.Fatalf("parseStatFS() error = %v", err)
	}
	if blockSize != 4096 || totalBlocks != 30254592 || freeBlocks != 30000000 {
		t.Fatalf("parseStatFS() = %d, %d, %d", blockSize, totalBlocks, freeBlocks)
	}
}
