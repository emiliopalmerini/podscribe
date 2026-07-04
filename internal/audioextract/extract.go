package audioextract

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
)

type Request struct {
	SourcePath string
	OutputPath string
}

type Result struct {
	SourcePath string
	Path       string
	Size       int64
	Transcoded bool
}

func Extract(ctx context.Context, req Request) (Result, error) {
	sourcePath := strings.TrimSpace(req.SourcePath)
	outputPath := strings.TrimSpace(req.OutputPath)
	if sourcePath == "" {
		return Result{}, apperr.New(apperr.CodeInvalidInput, "video source path cannot be empty")
	}
	if outputPath == "" {
		return Result{}, apperr.New(apperr.CodeInvalidInput, "audio extraction output path cannot be empty")
	}
	if samePath(sourcePath, outputPath) {
		return Result{}, apperr.New(apperr.CodeInvalidInput, "audio extraction output path must differ from the source video path")
	}

	info, err := os.Stat(sourcePath)
	if err != nil {
		return Result{}, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not read video file %s", sourcePath), err)
	}
	if info.IsDir() {
		return Result{}, apperr.New(apperr.CodeInvalidInput, "video source path must be a file")
	}

	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return Result{}, apperr.Wrap(apperr.CodeConfig, "ffmpeg not found in PATH; install ffmpeg to extract audio from video", err)
	}

	copyErr := runFFmpeg(ctx, ffmpegPath, streamCopyArgs(sourcePath, outputPath))
	if copyErr == nil {
		return result(sourcePath, outputPath, false)
	}

	_ = os.Remove(outputPath)
	transcodeErr := runFFmpeg(ctx, ffmpegPath, transcodeArgs(sourcePath, outputPath))
	if transcodeErr != nil {
		_ = os.Remove(outputPath)
		message := fmt.Sprintf("could not extract audio from video %s: %v; AAC fallback failed: %v", sourcePath, copyErr, transcodeErr)
		return Result{}, apperr.Wrap(apperr.CodeFilesystem, message, transcodeErr)
	}
	return result(sourcePath, outputPath, true)
}

func streamCopyArgs(sourcePath, outputPath string) []string {
	return []string{
		"-hide_banner",
		"-loglevel", "error",
		"-y",
		"-i", sourcePath,
		"-map", "0:a:0",
		"-vn",
		"-c:a", "copy",
		outputPath,
	}
}

func transcodeArgs(sourcePath, outputPath string) []string {
	return []string{
		"-hide_banner",
		"-loglevel", "error",
		"-y",
		"-i", sourcePath,
		"-map", "0:a:0",
		"-vn",
		"-c:a", "aac",
		"-b:a", "128k",
		outputPath,
	}
}

func runFFmpeg(ctx context.Context, ffmpegPath string, args []string) error {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, ffmpegPath, args...)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return fmt.Errorf("%s: %w", detail, err)
		}
		return err
	}
	return nil
}

func result(sourcePath, outputPath string, transcoded bool) (Result, error) {
	info, err := os.Stat(outputPath)
	if err != nil {
		return Result{}, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("ffmpeg completed but extracted audio was not written to %s", outputPath), err)
	}
	if info.IsDir() {
		return Result{}, apperr.New(apperr.CodeInvalidInput, "audio extraction output path must be a file")
	}
	if info.Size() == 0 {
		return Result{}, apperr.New(apperr.CodeFilesystem, fmt.Sprintf("ffmpeg wrote an empty audio file to %s", outputPath))
	}
	return Result{SourcePath: sourcePath, Path: outputPath, Size: info.Size(), Transcoded: transcoded}, nil
}

func TempOutputPath() (string, error) {
	file, err := os.CreateTemp("", "podscribe-video-audio-*.m4a")
	if err != nil {
		return "", apperr.Wrap(apperr.CodeFilesystem, "could not create temporary audio file", err)
	}
	path := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not close temporary audio file %s", path), err)
	}
	return filepath.Clean(path), nil
}

func samePath(a, b string) bool {
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA == nil && errB == nil {
		return filepath.Clean(absA) == filepath.Clean(absB)
	}
	return filepath.Clean(a) == filepath.Clean(b)
}
