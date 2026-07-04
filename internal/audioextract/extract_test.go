package audioextract

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
)

func TestExtractCopiesFirstAudioStream(t *testing.T) {
	dir := t.TempDir()
	argsPath := filepath.Join(dir, "ffmpeg-args.txt")
	installFakeFFmpeg(t, dir, fmt.Sprintf(`#!/bin/sh
: > %q
last=
for arg do
  printf '%%s\n' "$arg" >> %q
  last="$arg"
done
printf 'copied audio' > "$last"
`, argsPath, argsPath))

	source := filepath.Join(dir, "episode.mp4")
	output := filepath.Join(dir, "episode.m4a")
	if err := os.WriteFile(source, []byte("video"), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}

	result, err := Extract(context.Background(), Request{SourcePath: source, OutputPath: output})
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	if result.SourcePath != source || result.Path != output || result.Size == 0 || result.Transcoded {
		t.Fatalf("Extract() result = %+v, want copied output", result)
	}
	b, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if string(b) != "copied audio" {
		t.Fatalf("output = %q, want copied audio", string(b))
	}

	argsBytes, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	args := string(argsBytes)
	for _, want := range []string{
		"-i\n" + source,
		"-map\n0:a:0",
		"-vn",
		"-c:a\ncopy",
		output,
	} {
		if !strings.Contains(args, want) {
			t.Fatalf("ffmpeg args missing %q\n%s", want, args)
		}
	}
}

func TestExtractFallsBackToAACWhenStreamCopyFails(t *testing.T) {
	dir := t.TempDir()
	argsPath := filepath.Join(dir, "ffmpeg-args.txt")
	installFakeFFmpeg(t, dir, fmt.Sprintf(`#!/bin/sh
last=
mode=
for arg do
  printf '%%s\n' "$arg" >> %q
  if [ "$arg" = "copy" ]; then mode=copy; fi
  if [ "$arg" = "aac" ]; then mode=aac; fi
  last="$arg"
done
if [ "$mode" = "copy" ]; then
  printf partial > "$last"
  printf 'copy failed\n' >&2
  exit 1
fi
printf 'aac audio' > "$last"
`, argsPath))

	source := filepath.Join(dir, "episode.webm")
	output := filepath.Join(dir, "episode.m4a")
	if err := os.WriteFile(source, []byte("video"), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}

	result, err := Extract(context.Background(), Request{SourcePath: source, OutputPath: output})
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	if !result.Transcoded || result.Size == 0 {
		t.Fatalf("Extract() result = %+v, want transcoded output", result)
	}
	b, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if string(b) != "aac audio" {
		t.Fatalf("output = %q, want AAC fallback output", string(b))
	}

	argsBytes, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	args := string(argsBytes)
	if !strings.Contains(args, "-c:a\ncopy") || !strings.Contains(args, "-c:a\naac") || !strings.Contains(args, "-b:a\n128k") {
		t.Fatalf("ffmpeg args did not include copy then AAC fallback:\n%s", args)
	}
}

func TestExtractReportsMissingFFmpeg(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	source := filepath.Join(dir, "episode.mp4")
	output := filepath.Join(dir, "episode.m4a")
	if err := os.WriteFile(source, []byte("video"), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}

	_, err := Extract(context.Background(), Request{SourcePath: source, OutputPath: output})
	if err == nil {
		t.Fatal("Extract() error = nil, want missing ffmpeg error")
	}
	if apperr.Code(err) != apperr.CodeConfig || !strings.Contains(apperr.Message(err), "ffmpeg not found in PATH") {
		t.Fatalf("Extract() error = %v, code = %s", err, apperr.Code(err))
	}
}

func TestExtractReportsFailureAfterFallback(t *testing.T) {
	dir := t.TempDir()
	installFakeFFmpeg(t, dir, `#!/bin/sh
printf 'ffmpeg failed\n' >&2
exit 1
`)
	source := filepath.Join(dir, "episode.mp4")
	output := filepath.Join(dir, "episode.m4a")
	if err := os.WriteFile(source, []byte("video"), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}

	_, err := Extract(context.Background(), Request{SourcePath: source, OutputPath: output})
	if err == nil {
		t.Fatal("Extract() error = nil, want ffmpeg failure")
	}
	if apperr.Code(err) != apperr.CodeFilesystem || !strings.Contains(apperr.Message(err), "could not extract audio from video "+source) {
		t.Fatalf("Extract() error = %v, code = %s", err, apperr.Code(err))
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("output exists or stat failed unexpectedly: %v", err)
	}
}

func installFakeFFmpeg(t *testing.T, dir, script string) {
	t.Helper()
	path := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", dir)
}
