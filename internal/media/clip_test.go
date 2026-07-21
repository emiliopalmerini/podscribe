package media

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
)

func TestClipWritesAudioWithFFmpegStreamCopy(t *testing.T) {
	dir := t.TempDir()
	argsPath := filepath.Join(dir, "args.txt")
	installFakeFFmpeg(t, dir, argsPath)

	source := filepath.Join(dir, "episode.mp3")
	output := filepath.Join(dir, "clip.mp3")
	if err := os.WriteFile(source, []byte("audio"), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}

	result, err := Clip(context.Background(), ClipRequest{
		SourcePath: source,
		OutputPath: output,
		Slice:      Slice{StartSeconds: 1.2, EndSeconds: 1.8},
	})
	if err != nil {
		t.Fatalf("Clip() error = %v", err)
	}
	if result.OutputPath != output || result.SourcePath != source || result.DurationSeconds != 0.6000000000000001 {
		t.Fatalf("Clip() result = %+v", result)
	}
	if result.MediaType != MediaTypeAudio || !result.StreamCopy || result.Transcoded || result.Command != "ffmpeg" || result.RequiresExternal != "ffmpeg" {
		t.Fatalf("Clip() result metadata = %+v", result)
	}
	if b, err := os.ReadFile(output); err != nil || string(b) != "clip" {
		t.Fatalf("output content = %q, err=%v", string(b), err)
	}

	args := readArgs(t, argsPath)
	for _, want := range []string{
		"\n-hide_banner\n",
		"\n-loglevel\nerror\n",
		"\n-ss\n1.200\n",
		"\n-i\n" + source + "\n",
		"\n-t\n0.600\n",
		"\n-vn\n",
		"\n-c\ncopy\n",
		"\n-n\n",
		"\n" + output + "\n",
	} {
		if !strings.Contains(args, want) {
			t.Fatalf("ffmpeg args = %q, want %q", args, want)
		}
	}
}

func TestClipWritesVideoWithAccurateTranscode(t *testing.T) {
	dir := t.TempDir()
	argsPath := filepath.Join(dir, "args.txt")
	installFakeFFmpeg(t, dir, argsPath)

	source := filepath.Join(dir, "episode.mp4")
	output := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(source, []byte("video"), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}

	result, err := Clip(context.Background(), ClipRequest{
		SourcePath: source,
		OutputPath: output,
		Slice:      Slice{StartSeconds: 1.2, EndSeconds: 1.8},
	})
	if err != nil {
		t.Fatalf("Clip() error = %v", err)
	}
	if result.MediaType != MediaTypeVideo || result.StreamCopy || !result.Transcoded {
		t.Fatalf("Clip() result metadata = %+v", result)
	}

	args := readArgs(t, argsPath)
	for _, want := range []string{
		"\n-ss\n1.200\n",
		"\n-i\n" + source + "\n",
		"\n-t\n0.600\n",
		"\n-map\n0:v:0\n",
		"\n-map\n0:a:0?\n",
		"\n-c:v\nlibx264\n",
		"\n-preset\nveryfast\n",
		"\n-crf\n18\n",
		"\n-pix_fmt\nyuv420p\n",
		"\n-c:a\naac\n",
		"\n-b:a\n160k\n",
		"\n-n\n",
		"\n" + output + "\n",
	} {
		if !strings.Contains(args, want) {
			t.Fatalf("ffmpeg args = %q, want %q", args, want)
		}
	}
	if strings.Contains(args, "\n-vn\n") || strings.Contains(args, "\n-c\ncopy\n") {
		t.Fatalf("video ffmpeg args used audio-only stream copy:\n%s", args)
	}
}

func TestClipChoosesContainerCodecsForCommonVideoOutputs(t *testing.T) {
	tests := []struct {
		name       string
		extension  string
		videoCodec string
		audioCodec string
	}{
		{name: "m4v", extension: ".m4v", videoCodec: "libx264", audioCodec: "aac"},
		{name: "mov", extension: ".mov", videoCodec: "libx264", audioCodec: "aac"},
		{name: "mkv", extension: ".mkv", videoCodec: "libx264", audioCodec: "aac"},
		{name: "3gp", extension: ".3gp", videoCodec: "libx264", audioCodec: "aac"},
		{name: "webm", extension: ".webm", videoCodec: "libvpx-vp9", audioCodec: "libopus"},
		{name: "avi", extension: ".avi", videoCodec: "mpeg4", audioCodec: "mp3"},
		{name: "wmv", extension: ".wmv", videoCodec: "wmv2", audioCodec: "wmav2"},
		{name: "flv", extension: ".flv", videoCodec: "flv", audioCodec: "mp3"},
		{name: "mpg", extension: ".mpg", videoCodec: "mpeg2video", audioCodec: "mp2"},
		{name: "mpeg", extension: ".mpeg", videoCodec: "mpeg2video", audioCodec: "mp2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			argsPath := filepath.Join(dir, "args.txt")
			installFakeFFmpeg(t, dir, argsPath)

			source := filepath.Join(dir, "episode.mp4")
			output := filepath.Join(dir, "clip"+tt.extension)
			if err := os.WriteFile(source, []byte("video"), 0o644); err != nil {
				t.Fatalf("write source: %v", err)
			}

			result, err := Clip(context.Background(), ClipRequest{
				SourcePath: source,
				OutputPath: output,
				Slice:      Slice{StartSeconds: 2, EndSeconds: 3},
			})
			if err != nil {
				t.Fatalf("Clip() error = %v", err)
			}
			if result.MediaType != MediaTypeVideo || result.StreamCopy || !result.Transcoded {
				t.Fatalf("Clip() result = %+v, want video transcode", result)
			}

			args := readArgs(t, argsPath)
			for _, want := range []string{
				"\n-c:v\n" + tt.videoCodec + "\n",
				"\n-c:a\n" + tt.audioCodec + "\n",
			} {
				if !strings.Contains(args, want) {
					t.Fatalf("ffmpeg args = %q, want %q", args, want)
				}
			}
		})
	}
}

func TestClipVideoSourceCanWriteAudioClip(t *testing.T) {
	dir := t.TempDir()
	argsPath := filepath.Join(dir, "args.txt")
	installFakeFFmpeg(t, dir, argsPath)

	source := filepath.Join(dir, "episode.mp4")
	output := filepath.Join(dir, "clip.mp3")
	if err := os.WriteFile(source, []byte("video"), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}

	result, err := Clip(context.Background(), ClipRequest{
		SourcePath: source,
		OutputPath: output,
		Slice:      Slice{StartSeconds: 1, EndSeconds: 2},
	})
	if err != nil {
		t.Fatalf("Clip() error = %v", err)
	}
	if result.MediaType != MediaTypeAudio || !result.StreamCopy || result.Transcoded {
		t.Fatalf("Clip() result = %+v, want audio stream copy", result)
	}
	args := readArgs(t, argsPath)
	for _, want := range []string{"\n-vn\n", "\n-c\ncopy\n"} {
		if !strings.Contains(args, want) {
			t.Fatalf("ffmpeg args = %q, want %q", args, want)
		}
	}
}

func TestClipRejectsAudioSourceToVideoOutput(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "episode.mp3")
	output := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(source, []byte("audio"), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}

	_, err := Clip(context.Background(), ClipRequest{
		SourcePath: source,
		OutputPath: output,
		Slice:      Slice{StartSeconds: 1, EndSeconds: 2},
	})
	if err == nil {
		t.Fatal("Clip() error = nil, want invalid input")
	}
	if apperr.Code(err) != apperr.CodeInvalidInput || !strings.Contains(apperr.Message(err), "cannot write a video clip from an audio source") {
		t.Fatalf("Clip() error = %v, code=%s", err, apperr.Code(err))
	}
}

func TestClipRequiresForceToOverwrite(t *testing.T) {
	dir := t.TempDir()
	installFakeFFmpeg(t, dir, filepath.Join(dir, "args.txt"))

	source := filepath.Join(dir, "episode.mp3")
	output := filepath.Join(dir, "clip.mp3")
	if err := os.WriteFile(source, []byte("audio"), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}
	if err := os.WriteFile(output, []byte("existing"), 0o644); err != nil {
		t.Fatalf("write output: %v", err)
	}

	_, err := Clip(context.Background(), ClipRequest{
		SourcePath: source,
		OutputPath: output,
		Slice:      Slice{StartSeconds: 1.2, EndSeconds: 1.8},
	})
	if err == nil {
		t.Fatal("Clip() error = nil, want overwrite error")
	}
	if apperr.Code(err) != apperr.CodeFilesystem || !strings.Contains(apperr.Message(err), "use --force to overwrite") {
		t.Fatalf("Clip() error = %v, code=%s", err, apperr.Code(err))
	}
}

func TestClipReportsMissingFFmpeg(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)

	source := filepath.Join(dir, "episode.mp3")
	output := filepath.Join(dir, "clip.mp3")
	if err := os.WriteFile(source, []byte("audio"), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}

	_, err := Clip(context.Background(), ClipRequest{
		SourcePath: source,
		OutputPath: output,
		Slice:      Slice{StartSeconds: 1.2, EndSeconds: 1.8},
	})
	if err == nil {
		t.Fatal("Clip() error = nil, want missing ffmpeg error")
	}
	if apperr.Code(err) != apperr.CodeConfig || !strings.Contains(apperr.Message(err), "ffmpeg not found in PATH") {
		t.Fatalf("Clip() error = %v, code=%s", err, apperr.Code(err))
	}
}

func TestClipRejectsInvalidDuration(t *testing.T) {
	_, err := Clip(context.Background(), ClipRequest{
		SourcePath: "episode.mp3",
		OutputPath: "clip.mp3",
		Slice:      Slice{StartSeconds: 2, EndSeconds: 2},
	})
	if err == nil {
		t.Fatal("Clip() error = nil, want duration error")
	}
	if apperr.Code(err) != apperr.CodeInvalidInput {
		t.Fatalf("Clip() code = %s, want invalid_input", apperr.Code(err))
	}
}

func TestIsVideoPathRecognizesSupportedVideoExtensions(t *testing.T) {
	for _, path := range []string{"episode.mp4", "episode.m4v", "episode.mov", "episode.mkv", "episode.webm", "episode.avi", "episode.wmv", "episode.flv", "episode.mpg", "episode.mpeg", "episode.3gp"} {
		if !IsVideoPath(path) {
			t.Fatalf("IsVideoPath(%q) = false, want true", path)
		}
	}
	if IsVideoPath("episode.mp3") {
		t.Fatal("IsVideoPath(episode.mp3) = true, want false")
	}
}

func readArgs(t *testing.T, path string) string {
	t.Helper()
	argsBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fake ffmpeg args: %v", err)
	}
	return "\n" + string(argsBytes)
}

func installFakeFFmpeg(t *testing.T, dir, argsPath string) {
	t.Helper()
	path := filepath.Join(dir, "ffmpeg")
	script := `#!/bin/sh
printf '%s\n' "$@" > "$FAKE_FFMPEG_ARGS"
last=
for arg do
  last="$arg"
done
printf clip > "$last"
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("FAKE_FFMPEG_ARGS", argsPath)
}
