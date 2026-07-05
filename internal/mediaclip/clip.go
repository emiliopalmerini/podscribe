package mediaclip

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
)

const (
	MediaTypeAudio = "audio"
	MediaTypeVideo = "video"
)

type Request struct {
	SourcePath   string
	OutputPath   string
	StartSeconds float64
	EndSeconds   float64
	Force        bool
}

type Result struct {
	SourcePath       string  `json:"source_path"`
	OutputPath       string  `json:"output_path"`
	StartSeconds     float64 `json:"start_seconds"`
	EndSeconds       float64 `json:"end_seconds"`
	DurationSeconds  float64 `json:"duration_seconds"`
	MediaType        string  `json:"media_type"`
	Command          string  `json:"command"`
	StreamCopy       bool    `json:"stream_copy"`
	Transcoded       bool    `json:"transcoded"`
	RequiresExternal string  `json:"requires_external"`
}

func Clip(ctx context.Context, req Request) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sourcePath := strings.TrimSpace(req.SourcePath)
	outputPath := strings.TrimSpace(req.OutputPath)
	if sourcePath == "" {
		return Result{}, apperr.New(apperr.CodeInvalidInput, "source media path cannot be empty")
	}
	if outputPath == "" {
		return Result{}, apperr.New(apperr.CodeInvalidInput, "clip output path cannot be empty")
	}
	if req.EndSeconds <= req.StartSeconds {
		return Result{}, apperr.New(apperr.CodeInvalidInput, "clip duration must be greater than 0")
	}
	if samePath(sourcePath, outputPath) {
		return Result{}, apperr.New(apperr.CodeInvalidInput, "clip output path must differ from the source media path")
	}

	mediaType, err := outputMediaType(sourcePath, outputPath)
	if err != nil {
		return Result{}, err
	}

	info, err := os.Stat(sourcePath)
	if err != nil {
		return Result{}, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not read source media %s", sourcePath), err)
	}
	if info.IsDir() {
		return Result{}, apperr.New(apperr.CodeInvalidInput, "source media path must be a file")
	}
	if err := ensureWritableOutput(outputPath, req.Force); err != nil {
		return Result{}, err
	}

	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return Result{}, apperr.Wrap(apperr.CodeConfig, "ffmpeg not found in PATH; install ffmpeg to use --clip-out", err)
	}

	duration := req.EndSeconds - req.StartSeconds
	args, err := ffmpegArgs(mediaType, sourcePath, outputPath, req.StartSeconds, duration, req.Force)
	if err != nil {
		return Result{}, err
	}

	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, ffmpegPath, args...)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		message := fmt.Sprintf("could not write %s clip to %s", mediaType, outputPath)
		if detail != "" {
			message += ": " + detail
		}
		return Result{}, apperr.Wrap(apperr.CodeFilesystem, message, err)
	}
	if _, err := os.Stat(outputPath); err != nil {
		return Result{}, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("ffmpeg completed but %s clip was not written to %s", mediaType, outputPath), err)
	}

	return Result{
		SourcePath:       sourcePath,
		OutputPath:       outputPath,
		StartSeconds:     req.StartSeconds,
		EndSeconds:       req.EndSeconds,
		DurationSeconds:  duration,
		MediaType:        mediaType,
		Command:          "ffmpeg",
		StreamCopy:       mediaType == MediaTypeAudio,
		Transcoded:       mediaType == MediaTypeVideo,
		RequiresExternal: "ffmpeg",
	}, nil
}

func IsVideoPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".m4v", ".mov", ".mkv", ".webm", ".avi", ".wmv", ".flv", ".mpg", ".mpeg", ".3gp":
		return true
	default:
		return false
	}
}

func outputMediaType(sourcePath, outputPath string) (string, error) {
	if !IsVideoPath(outputPath) {
		return MediaTypeAudio, nil
	}
	if !IsVideoPath(sourcePath) {
		return "", apperr.New(apperr.CodeInvalidInput, "cannot write a video clip from an audio source; choose an audio output extension")
	}
	return MediaTypeVideo, nil
}

func ffmpegArgs(mediaType, sourcePath, outputPath string, startSeconds, durationSeconds float64, force bool) ([]string, error) {
	args := []string{
		"-hide_banner",
		"-loglevel", "error",
		"-ss", formatSeconds(startSeconds),
		"-i", sourcePath,
		"-t", formatSeconds(durationSeconds),
	}
	switch mediaType {
	case MediaTypeAudio:
		args = append(args, "-vn", "-c", "copy")
	case MediaTypeVideo:
		codecArgs, err := videoCodecArgs(outputPath)
		if err != nil {
			return nil, err
		}
		args = append(args, "-map", "0:v:0", "-map", "0:a:0?")
		args = append(args, codecArgs...)
	default:
		return nil, apperr.New(apperr.CodeInvalidInput, "clip media type must be audio or video")
	}
	if force {
		args = append(args, "-y")
	} else {
		args = append(args, "-n")
	}
	return append(args, outputPath), nil
}

func videoCodecArgs(outputPath string) ([]string, error) {
	switch strings.ToLower(filepath.Ext(outputPath)) {
	case ".mp4", ".m4v", ".mov", ".mkv", ".3gp":
		return []string{"-c:v", "libx264", "-preset", "veryfast", "-crf", "18", "-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "160k"}, nil
	case ".webm":
		return []string{"-c:v", "libvpx-vp9", "-b:v", "0", "-crf", "32", "-c:a", "libopus", "-b:a", "128k"}, nil
	case ".avi":
		return []string{"-c:v", "mpeg4", "-q:v", "3", "-c:a", "mp3", "-b:a", "160k"}, nil
	case ".wmv":
		return []string{"-c:v", "wmv2", "-q:v", "3", "-c:a", "wmav2", "-b:a", "160k"}, nil
	case ".flv":
		return []string{"-c:v", "flv", "-q:v", "3", "-c:a", "mp3", "-b:a", "160k"}, nil
	case ".mpg", ".mpeg":
		return []string{"-c:v", "mpeg2video", "-q:v", "3", "-c:a", "mp2", "-b:a", "192k"}, nil
	default:
		return nil, apperr.New(apperr.CodeInvalidInput, "video clip output extension is not supported")
	}
}

func ensureWritableOutput(path string, force bool) error {
	info, err := os.Stat(path)
	if err == nil {
		if info.IsDir() {
			return apperr.New(apperr.CodeInvalidInput, "clip output path must be a file")
		}
		if !force {
			return apperr.New(apperr.CodeFilesystem, fmt.Sprintf("%s already exists; use --force to overwrite", path))
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not inspect %s", path), err)
	}
	return nil
}

func samePath(a, b string) bool {
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA == nil && errB == nil {
		return filepath.Clean(absA) == filepath.Clean(absB)
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func formatSeconds(seconds float64) string {
	return strconv.FormatFloat(seconds, 'f', 3, 64)
}
