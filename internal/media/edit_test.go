package media

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEditWritesMultiSliceAudioTransactionally(t *testing.T) {
	tmp := t.TempDir()
	source := filepath.Join(tmp, "episode.wav")
	output := filepath.Join(tmp, "episode.edited.mp3")
	writeEditTestFile(t, source, "source")
	argsPath := installFakeEditFFmpeg(t, tmp, false)

	result, err := Edit(context.Background(), EditRequest{
		Slices:  []Slice{{StartSeconds: 0, EndSeconds: 1}, {StartSeconds: 2, EndSeconds: 3.5}},
		Targets: []EditTarget{{Name: "episode", SourcePath: source, OutputPath: output}},
	})
	if err != nil {
		t.Fatalf("Edit() error = %v", err)
	}
	if result.DurationSeconds != 2.5 || len(result.Outputs) != 1 {
		t.Fatalf("result = %+v", result)
	}
	if got := readEditTestFile(t, output); got != "rendered" {
		t.Fatalf("output = %q, want rendered", got)
	}
	args := readEditTestFile(t, argsPath)
	for _, want := range []string{
		"atrim=start_sample=0:end_sample=48000",
		"atrim=start_sample=96000:end_sample=168000",
		"concat=n=2:v=0:a=1",
		"libmp3lame",
		"-nostdin",
	} {
		if !strings.Contains(args, want) {
			t.Fatalf("ffmpeg args missing %q:\n%s", want, args)
		}
	}
	if strings.Contains(args, output) {
		t.Fatalf("ffmpeg received final output path:\n%s", args)
	}
	assertNoEditTemporaryFiles(t, tmp)
}

func TestEditWritesAlignedStemsWithOffsets(t *testing.T) {
	tmp := t.TempDir()
	host := filepath.Join(tmp, "host.wav")
	guest := filepath.Join(tmp, "guest.wav")
	hostOut := filepath.Join(tmp, "host.edited.wav")
	guestOut := filepath.Join(tmp, "guest.edited.wav")
	writeEditTestFile(t, host, "host")
	writeEditTestFile(t, guest, "guest")
	argsPath := installFakeEditFFmpeg(t, tmp, false)

	result, err := Edit(context.Background(), EditRequest{
		Slices: []Slice{{StartSeconds: 1, EndSeconds: 2}, {StartSeconds: 4, EndSeconds: 6}},
		Targets: []EditTarget{
			{Name: "host", SourcePath: host, OutputPath: hostOut, Offset: 500 * time.Millisecond},
			{Name: "guest", SourcePath: guest, OutputPath: guestOut, Offset: -250 * time.Millisecond},
		},
	})
	if err != nil {
		t.Fatalf("Edit() error = %v", err)
	}
	if result.DurationSeconds != 3 || len(result.Outputs) != 2 {
		t.Fatalf("result = %+v", result)
	}
	for _, path := range []string{hostOut, guestOut} {
		if got := readEditTestFile(t, path); got != "rendered" {
			t.Fatalf("%s = %q, want rendered", path, got)
		}
	}
	args := readEditTestFile(t, argsPath)
	for _, want := range []string{"adelay=24000S:all=1", "atrim=start_sample=12000"} {
		if !strings.Contains(args, want) {
			t.Fatalf("ffmpeg args missing %q:\n%s", want, args)
		}
	}
	if strings.Contains(args, "aformat=channel_layouts=mono") {
		t.Fatalf("edit unexpectedly downmixed source channels:\n%s", args)
	}
	assertNoEditTemporaryFiles(t, tmp)
}

func TestEditUsesVideoFiltersAndContainerCodecs(t *testing.T) {
	tmp := t.TempDir()
	source := filepath.Join(tmp, "episode.mp4")
	output := filepath.Join(tmp, "episode.edited.mp4")
	writeEditTestFile(t, source, "video")
	argsPath := installFakeEditFFmpeg(t, tmp, false)

	_, err := Edit(context.Background(), EditRequest{
		Slices:  []Slice{{StartSeconds: 1, EndSeconds: 2}},
		Targets: []EditTarget{{Name: "episode", SourcePath: source, OutputPath: output}},
	})
	if err != nil {
		t.Fatalf("Edit() error = %v", err)
	}
	args := readEditTestFile(t, argsPath)
	for _, want := range []string{"trim=start=1:end=2", "concat=n=1:v=1:a=1", "libx264", "aac"} {
		if !strings.Contains(args, want) {
			t.Fatalf("ffmpeg args missing %q:\n%s", want, args)
		}
	}
}

func TestEditFailurePreservesExistingOutputs(t *testing.T) {
	tmp := t.TempDir()
	source := filepath.Join(tmp, "episode.wav")
	output := filepath.Join(tmp, "episode.edited.wav")
	writeEditTestFile(t, source, "source")
	writeEditTestFile(t, output, "original")
	installFakeEditFFmpeg(t, tmp, true)

	_, err := Edit(context.Background(), EditRequest{
		Slices:  []Slice{{StartSeconds: 0, EndSeconds: 1}},
		Targets: []EditTarget{{Name: "episode", SourcePath: source, OutputPath: output}},
		Force:   true,
	})
	if err == nil || !strings.Contains(err.Error(), "fake failure") {
		t.Fatalf("Edit() error = %v, want fake failure", err)
	}
	if got := readEditTestFile(t, output); got != "original" {
		t.Fatalf("existing output = %q, want original", got)
	}
	assertNoEditTemporaryFiles(t, tmp)
}

func TestEditRejectsUnsafeRequestsBeforeFFmpeg(t *testing.T) {
	tmp := t.TempDir()
	source := filepath.Join(tmp, "episode.wav")
	writeEditTestFile(t, source, "source")

	tests := []struct {
		name string
		req  EditRequest
		want string
	}{
		{name: "no slices", req: EditRequest{Targets: []EditTarget{{SourcePath: source, OutputPath: filepath.Join(tmp, "out.wav")}}}, want: "slice"},
		{name: "same source and output", req: EditRequest{Slices: []Slice{{EndSeconds: 1}}, Targets: []EditTarget{{SourcePath: source, OutputPath: source}}, Force: true}, want: "differ"},
		{name: "duplicate output", req: EditRequest{Slices: []Slice{{EndSeconds: 1}}, Targets: []EditTarget{{Name: "a", SourcePath: source, OutputPath: filepath.Join(tmp, "out.wav")}, {Name: "b", SourcePath: source, OutputPath: filepath.Join(tmp, "out.wav")}}}, want: "duplicate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Edit(context.Background(), tt.req)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Edit() error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestEditRejectsOutputThatOverwritesAnotherSource(t *testing.T) {
	tmp := t.TempDir()
	sourceA := filepath.Join(tmp, "a.wav")
	sourceB := filepath.Join(tmp, "b.wav")
	writeEditTestFile(t, sourceA, "a")
	writeEditTestFile(t, sourceB, "b")

	_, err := Edit(context.Background(), EditRequest{
		Slices: []Slice{{StartSeconds: 0, EndSeconds: 1}},
		Targets: []EditTarget{
			{Name: "a", SourcePath: sourceA, OutputPath: sourceB},
			{Name: "b", SourcePath: sourceB, OutputPath: filepath.Join(tmp, "out.wav")},
		},
		Force: true,
	})
	if err == nil || !strings.Contains(err.Error(), "differ from every source") {
		t.Fatalf("Edit() error = %v, want cross-source collision", err)
	}
}

func TestEditReportsMissingFFmpeg(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("PATH", tmp)
	source := filepath.Join(tmp, "episode.wav")
	writeEditTestFile(t, source, "source")

	_, err := Edit(context.Background(), EditRequest{
		Slices:  []Slice{{StartSeconds: 0, EndSeconds: 1}},
		Targets: []EditTarget{{SourcePath: source, OutputPath: filepath.Join(tmp, "out.wav")}},
	})
	if err == nil || !strings.Contains(err.Error(), "ffmpeg not found") {
		t.Fatalf("Edit() error = %v, want missing ffmpeg", err)
	}
}

func TestPublishEditOutputsDoesNotReplaceFileCreatedAfterValidation(t *testing.T) {
	tmp := t.TempDir()
	source := filepath.Join(tmp, "episode.wav")
	output := filepath.Join(tmp, "episode.edited.wav")
	writeEditTestFile(t, source, "source")
	targets, err := validateEditRequest(EditRequest{
		Slices:  []Slice{{StartSeconds: 0, EndSeconds: 1}},
		Targets: []EditTarget{{SourcePath: source, OutputPath: output}},
	})
	if err != nil {
		t.Fatal(err)
	}
	staged, err := stageEditOutputs(targets)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupEditStages(staged)
	writeEditTestFile(t, staged[0].path, "rendered")
	writeEditTestFile(t, output, "created concurrently")

	err = publishEditOutputs(staged, false)
	if err == nil || !strings.Contains(err.Error(), "use --force") {
		t.Fatalf("publishEditOutputs() error = %v, want overwrite error", err)
	}
	if got := readEditTestFile(t, output); got != "created concurrently" {
		t.Fatalf("concurrent output = %q, want preserved", got)
	}
}

func installFakeEditFFmpeg(t *testing.T, dir string, fail bool) string {
	t.Helper()
	argsPath := filepath.Join(dir, "edit-ffmpeg.args")
	script := "#!/bin/sh\n" +
		"for arg in \"$@\"; do\n" +
		"  printf '%s\\n' \"$arg\" >> \"$EDIT_FFMPEG_ARGS\"\n" +
		"  case \"$arg\" in *.podscribe-*) printf rendered > \"$arg\" ;; esac\n" +
		"done\n"
	if fail {
		script += "printf 'fake failure\\n' >&2\nexit 1\n"
	}
	path := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDIT_FFMPEG_ARGS", argsPath)
	t.Setenv("PATH", dir)
	return argsPath
}

func writeEditTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readEditTestFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func assertNoEditTemporaryFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".podscribe-") {
			t.Fatalf("temporary file remains: %s", entry.Name())
		}
	}
}
