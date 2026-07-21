package media

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
)

const editSampleRate = 48000

type EditTarget struct {
	Name       string        `json:"name"`
	SourcePath string        `json:"source_path"`
	OutputPath string        `json:"output_path"`
	Offset     time.Duration `json:"-"`
}

type EditRequest struct {
	Slices  []Slice
	Targets []EditTarget
	Force   bool
}

type EditOutput struct {
	Name       string `json:"name"`
	SourcePath string `json:"source_path"`
	OutputPath string `json:"output_path"`
	MediaType  string `json:"media_type"`
	Size       int64  `json:"size"`
}

type EditResult struct {
	DurationSeconds  float64      `json:"duration_seconds"`
	Outputs          []EditOutput `json:"outputs"`
	Command          string       `json:"command"`
	Transcoded       bool         `json:"transcoded"`
	RequiresExternal string       `json:"requires_external"`
}

type sourceFile struct {
	path string
	kind string
}

type outputFile struct {
	path string
	kind string
}

type validatedEditTarget struct {
	name   string
	source sourceFile
	output outputFile
	offset time.Duration
}

type stagedEditOutput struct {
	target     validatedEditTarget
	path       string
	backupPath string
	published  bool
}

func Edit(ctx context.Context, req EditRequest) (EditResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	targets, err := validateEditRequest(req)
	if err != nil {
		return EditResult{}, err
	}
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return EditResult{}, apperr.Wrap(apperr.CodeConfig, "ffmpeg not found in PATH; install ffmpeg to edit media", err)
	}
	staged, err := stageEditOutputs(targets)
	if err != nil {
		return EditResult{}, err
	}
	defer cleanupEditStages(staged)

	args, err := editFFmpegArgs(req.Slices, staged)
	if err != nil {
		return EditResult{}, err
	}
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, ffmpegPath, args...)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return EditResult{}, ctxErr
		}
		message := "could not write edited media with ffmpeg"
		if detail := strings.TrimSpace(stderr.String()); detail != "" {
			message += ": " + detail
		}
		return EditResult{}, apperr.Wrap(apperr.CodeFilesystem, message, err)
	}
	for _, stage := range staged {
		info, err := os.Stat(stage.path)
		if err != nil {
			return EditResult{}, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("ffmpeg did not write edited media for %s", stage.target.output.path), err)
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return EditResult{}, apperr.New(apperr.CodeFilesystem, fmt.Sprintf("ffmpeg wrote an empty edited media file for %s", stage.target.output.path))
		}
	}
	if err := ctx.Err(); err != nil {
		return EditResult{}, err
	}
	if err := publishEditOutputs(staged, req.Force); err != nil {
		return EditResult{}, err
	}

	result := EditResult{
		DurationSeconds:  TotalDurationSeconds(req.Slices),
		Command:          "ffmpeg",
		Transcoded:       true,
		RequiresExternal: "ffmpeg",
	}
	for _, stage := range staged {
		info, err := os.Stat(stage.target.output.path)
		if err != nil {
			return EditResult{}, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("published edited media is missing at %s", stage.target.output.path), err)
		}
		result.Outputs = append(result.Outputs, EditOutput{
			Name:       stage.target.name,
			SourcePath: stage.target.source.path,
			OutputPath: stage.target.output.path,
			MediaType:  stage.target.output.kind,
			Size:       info.Size(),
		})
	}
	return result, nil
}

func validateEditRequest(req EditRequest) ([]validatedEditTarget, error) {
	if err := ValidateSlices(req.Slices); err != nil {
		return nil, err
	}
	if len(req.Targets) == 0 {
		return nil, apperr.New(apperr.CodeInvalidInput, "provide at least one edited media target")
	}
	seenNames := map[string]struct{}{}
	seenOutputs := map[string]struct{}{}
	targets := make([]validatedEditTarget, 0, len(req.Targets))
	for _, target := range req.Targets {
		name := strings.TrimSpace(target.Name)
		sourcePath := strings.TrimSpace(target.SourcePath)
		outputPath := strings.TrimSpace(target.OutputPath)
		if sourcePath == "" || outputPath == "" {
			return nil, apperr.New(apperr.CodeInvalidInput, "edited media source and output paths cannot be empty")
		}
		if name == "" {
			name = strings.TrimSuffix(filepath.Base(sourcePath), filepath.Ext(sourcePath))
		}
		if _, exists := seenNames[name]; exists {
			return nil, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("duplicate edited media target name %q", name))
		}
		seenNames[name] = struct{}{}
		if samePath(sourcePath, outputPath) {
			return nil, apperr.New(apperr.CodeInvalidInput, "edited media output path must differ from every source path")
		}
		outputIdentity, err := canonicalEditPath(outputPath)
		if err != nil {
			return nil, err
		}
		if _, exists := seenOutputs[outputIdentity]; exists {
			return nil, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("duplicate edited media output path %s", outputPath))
		}
		seenOutputs[outputIdentity] = struct{}{}

		sourceInfo, err := os.Stat(sourcePath)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not read media source %s", sourcePath), err)
		}
		if !sourceInfo.Mode().IsRegular() {
			return nil, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("media source %s must be a regular file", sourcePath))
		}
		kind, err := outputMediaType(sourcePath, outputPath)
		if err != nil {
			return nil, err
		}
		if len(req.Targets) > 1 && (IsVideoPath(sourcePath) || kind == MediaTypeVideo) {
			return nil, apperr.New(apperr.CodeInvalidInput, "multi-target edits support audio stems only")
		}
		if kind == MediaTypeVideo && target.Offset != 0 {
			return nil, apperr.New(apperr.CodeInvalidInput, "video edit targets cannot have a track offset")
		}
		parent := filepath.Dir(outputPath)
		parentInfo, err := os.Stat(parent)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not inspect edited media output directory %s", parent), err)
		}
		if !parentInfo.IsDir() {
			return nil, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("edited media output parent %s must be a directory", parent))
		}
		if info, err := os.Stat(outputPath); err == nil {
			if info.IsDir() {
				return nil, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("edited media output %s must be a file", outputPath))
			}
			if !req.Force {
				return nil, apperr.New(apperr.CodeFilesystem, fmt.Sprintf("%s already exists; use --force to overwrite", outputPath))
			}
		} else if !os.IsNotExist(err) {
			return nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not inspect edited media output %s", outputPath), err)
		}
		targets = append(targets, validatedEditTarget{
			name: name,
			source: sourceFile{
				path: sourcePath,
				kind: map[bool]string{true: MediaTypeVideo, false: MediaTypeAudio}[IsVideoPath(sourcePath)],
			},
			output: outputFile{path: outputPath, kind: kind},
			offset: target.Offset,
		})
	}
	for _, target := range targets {
		for _, other := range targets {
			if samePath(target.output.path, other.source.path) {
				return nil, apperr.New(apperr.CodeInvalidInput, "edited media output path must differ from every source path")
			}
		}
	}
	return targets, nil
}

func stageEditOutputs(targets []validatedEditTarget) ([]*stagedEditOutput, error) {
	staged := make([]*stagedEditOutput, 0, len(targets))
	for _, target := range targets {
		ext := filepath.Ext(target.output.path)
		stem := strings.TrimSuffix(filepath.Base(target.output.path), ext)
		file, err := os.CreateTemp(filepath.Dir(target.output.path), "."+stem+".podscribe-*"+ext)
		if err != nil {
			cleanupEditStages(staged)
			return nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not stage edited media for %s", target.output.path), err)
		}
		path := file.Name()
		if err := file.Close(); err != nil {
			_ = os.Remove(path)
			cleanupEditStages(staged)
			return nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not close staged media for %s", target.output.path), err)
		}
		staged = append(staged, &stagedEditOutput{target: target, path: path})
	}
	return staged, nil
}

func cleanupEditStages(staged []*stagedEditOutput) {
	for _, stage := range staged {
		if !stage.published && stage.path != "" {
			_ = os.Remove(stage.path)
		}
		if stage.backupPath != "" {
			_ = os.Remove(stage.backupPath)
		}
	}
}

func publishEditOutputs(staged []*stagedEditOutput, force bool) error {
	for _, stage := range staged {
		if _, err := os.Stat(stage.target.output.path); os.IsNotExist(err) {
			continue
		} else if err != nil {
			rollbackEditOutputs(staged)
			return apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not inspect edited media output %s", stage.target.output.path), err)
		}
		if !force {
			return apperr.New(apperr.CodeFilesystem, fmt.Sprintf("%s already exists; use --force to overwrite", stage.target.output.path))
		}
		backup, err := os.CreateTemp(filepath.Dir(stage.target.output.path), ".podscribe-backup-*")
		if err != nil {
			rollbackEditOutputs(staged)
			return apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not back up existing output %s", stage.target.output.path), err)
		}
		stage.backupPath = backup.Name()
		if err := backup.Close(); err != nil {
			rollbackEditOutputs(staged)
			return apperr.Wrap(apperr.CodeFilesystem, "could not close edited media backup", err)
		}
		_ = os.Remove(stage.backupPath)
		if err := os.Rename(stage.target.output.path, stage.backupPath); err != nil {
			rollbackEditOutputs(staged)
			return apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not preserve existing output %s", stage.target.output.path), err)
		}
	}
	for _, stage := range staged {
		if err := os.Rename(stage.path, stage.target.output.path); err != nil {
			rollbackEditOutputs(staged)
			return apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not publish edited media to %s", stage.target.output.path), err)
		}
		stage.published = true
	}
	for _, stage := range staged {
		if stage.backupPath != "" {
			_ = os.Remove(stage.backupPath)
			stage.backupPath = ""
		}
	}
	return nil
}

func rollbackEditOutputs(staged []*stagedEditOutput) {
	for i := len(staged) - 1; i >= 0; i-- {
		stage := staged[i]
		if stage.published {
			_ = os.Remove(stage.target.output.path)
			stage.published = false
		}
		if stage.backupPath != "" {
			_ = os.Rename(stage.backupPath, stage.target.output.path)
			stage.backupPath = ""
		}
	}
}

func editFFmpegArgs(slices []Slice, staged []*stagedEditOutput) ([]string, error) {
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y"}
	for _, stage := range staged {
		args = append(args, "-i", stage.target.source.path)
	}
	var graph []string
	for i, stage := range staged {
		if stage.target.output.kind == MediaTypeVideo {
			graph = append(graph, editVideoGraph(i, slices)...)
		} else {
			graph = append(graph, editAudioGraph(i, slices, stage.target.offset)...)
		}
	}
	args = append(args, "-filter_complex", strings.Join(graph, ";"))
	for i, stage := range staged {
		if stage.target.output.kind == MediaTypeVideo {
			args = append(args, "-map", fmt.Sprintf("[vout%d]", i), "-map", fmt.Sprintf("[aout%d]", i))
			codecs, err := videoCodecArgs(stage.target.output.path)
			if err != nil {
				return nil, err
			}
			args = append(args, codecs...)
		} else {
			args = append(args, "-map", fmt.Sprintf("[aout%d]", i), "-vn")
			args = append(args, editAudioCodecArgs(stage.target.output.path)...)
		}
		args = append(args, "-map_metadata", "-1", "-map_chapters", "-1", stage.path)
	}
	return args, nil
}

func editAudioGraph(input int, slices []Slice, offset time.Duration) []string {
	base := fmt.Sprintf("a%dbase", input)
	filters := []string{"aresample=48000"}
	if offset > 0 {
		filters = append(filters, fmt.Sprintf("adelay=%dS:all=1", editDurationSamples(offset)))
	} else if offset < 0 {
		filters = append(filters, fmt.Sprintf("atrim=start_sample=%d", editDurationSamples(-offset)))
	}
	filters = append(filters, "asetpts=PTS-STARTPTS", "apad")
	parts := []string{fmt.Sprintf("[%d:a:0]%s[%s]", input, strings.Join(filters, ","), base)}
	inputs := editSplit(base, fmt.Sprintf("a%d", input), len(slices), "asplit", &parts)
	var concat strings.Builder
	for i, slice := range slices {
		label := fmt.Sprintf("a%dr%d", input, i)
		parts = append(parts, fmt.Sprintf("[%s]atrim=start_sample=%d:end_sample=%d,asetpts=PTS-STARTPTS[%s]", inputs[i], editSecondsSamples(slice.StartSeconds), editSecondsSamples(slice.EndSeconds), label))
		fmt.Fprintf(&concat, "[%s]", label)
	}
	parts = append(parts, fmt.Sprintf("%sconcat=n=%d:v=0:a=1[aout%d]", concat.String(), len(slices), input))
	return parts
}

func editVideoGraph(input int, slices []Slice) []string {
	parts := []string{
		fmt.Sprintf("[%d:v:0]setpts=PTS-STARTPTS[v%dbase]", input, input),
		fmt.Sprintf("[%d:a:0]aresample=48000,asetpts=PTS-STARTPTS[a%dbase]", input, input),
	}
	videoInputs := editSplit(fmt.Sprintf("v%dbase", input), fmt.Sprintf("v%d", input), len(slices), "split", &parts)
	audioInputs := editSplit(fmt.Sprintf("a%dbase", input), fmt.Sprintf("va%d", input), len(slices), "asplit", &parts)
	var concat strings.Builder
	for i, slice := range slices {
		videoLabel := fmt.Sprintf("v%dr%d", input, i)
		audioLabel := fmt.Sprintf("va%dr%d", input, i)
		parts = append(parts,
			fmt.Sprintf("[%s]trim=start=%s:end=%s,setpts=PTS-STARTPTS[%s]", videoInputs[i], editFormatSeconds(slice.StartSeconds), editFormatSeconds(slice.EndSeconds), videoLabel),
			fmt.Sprintf("[%s]atrim=start_sample=%d:end_sample=%d,asetpts=PTS-STARTPTS[%s]", audioInputs[i], editSecondsSamples(slice.StartSeconds), editSecondsSamples(slice.EndSeconds), audioLabel),
		)
		fmt.Fprintf(&concat, "[%s][%s]", videoLabel, audioLabel)
	}
	parts = append(parts, fmt.Sprintf("%sconcat=n=%d:v=1:a=1[vout%d][aout%d]", concat.String(), len(slices), input, input))
	return parts
}

func editSplit(base, prefix string, count int, filter string, parts *[]string) []string {
	if count == 1 {
		return []string{base}
	}
	labels := make([]string, count)
	var outputs strings.Builder
	for i := range labels {
		labels[i] = fmt.Sprintf("%sin%d", prefix, i)
		fmt.Fprintf(&outputs, "[%s]", labels[i])
	}
	*parts = append(*parts, fmt.Sprintf("[%s]%s=%d%s", base, filter, count, outputs.String()))
	return labels
}

func editAudioCodecArgs(path string) []string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp3":
		return []string{"-c:a", "libmp3lame", "-b:a", "192k"}
	case ".m4a", ".aac":
		return []string{"-c:a", "aac", "-b:a", "192k"}
	case ".wav":
		return []string{"-c:a", "pcm_s16le"}
	case ".flac":
		return []string{"-c:a", "flac"}
	case ".ogg", ".opus":
		return []string{"-c:a", "libopus", "-b:a", "160k"}
	default:
		return nil
	}
}

func editSecondsSamples(seconds float64) int64 {
	return int64(math.Round(seconds * editSampleRate))
}

func editDurationSamples(duration time.Duration) int64 {
	return int64(math.Round(duration.Seconds() * editSampleRate))
}

func editFormatSeconds(seconds float64) string {
	return strconv.FormatFloat(seconds, 'f', -1, 64)
}

func canonicalEditPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not resolve path %s", path), err)
	}
	return filepath.Clean(abs), nil
}
