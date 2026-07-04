package render

import (
	"fmt"
	"html"
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/emiliopalmerini/elevenlabs-go/elevenlabs"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
)

type SubtitleFormat string

const (
	SubtitleFormatSRT SubtitleFormat = "srt"
	SubtitleFormatVTT SubtitleFormat = "vtt"

	defaultSubtitleMaxLineChars       = 32
	defaultSubtitleMaxLines           = 2
	defaultSubtitleMaxCueDurationSecs = 4.0
	defaultSubtitleSilenceGapSecs     = 0.8
	minSubtitleCueDurationSecs        = 0.001
)

type SubtitleOptions struct {
	SpeakerNames          []string
	HideSpeakerLabels     bool
	MaxLineChars          int
	MaxLines              int
	MaxCueDurationSeconds float64
	SilenceGapSeconds     float64
	StartSeconds          *float64
	EndSeconds            *float64
	TimeOffsetSeconds     float64
}

type SubtitleResult struct {
	Format        SubtitleFormat
	Content       string
	Cues          []SubtitleCue
	SpeakerLabels []string
}

type SubtitleCue struct {
	StartSeconds float64
	EndSeconds   float64
	Lines        []string
	SpeakerLabel string
}

type subtitleWord struct {
	Text         string
	Type         string
	StartSeconds float64
	EndSeconds   float64
	SpeakerKey   string
	SpeakerLabel string
	Order        int
}

type subtitleCueBuilder struct {
	StartSeconds float64
	EndSeconds   float64
	SpeakerKey   string
	SpeakerLabel string
	Text         strings.Builder
	HasWords     bool
}

func Subtitle(resp *elevenlabs.Transcript, format SubtitleFormat, opts SubtitleOptions) (SubtitleResult, error) {
	switch format {
	case SubtitleFormatSRT, SubtitleFormatVTT:
	default:
		return SubtitleResult{}, apperr.New(apperr.CodeInvalidInput, "subtitle format must be srt or vtt")
	}

	cues, speakerLabels, err := BuildSubtitleCues(resp, opts)
	if err != nil {
		return SubtitleResult{}, err
	}

	content := ""
	switch format {
	case SubtitleFormatSRT:
		content = renderSRT(cues)
	case SubtitleFormatVTT:
		content = renderVTT(cues)
	}

	return SubtitleResult{
		Format:        format,
		Content:       content,
		Cues:          cues,
		SpeakerLabels: speakerLabels,
	}, nil
}

func BuildSubtitleCues(resp *elevenlabs.Transcript, opts SubtitleOptions) ([]SubtitleCue, []string, error) {
	opts = subtitleOptionsWithDefaults(opts)
	if opts.StartSeconds != nil && opts.EndSeconds != nil && *opts.EndSeconds <= *opts.StartSeconds {
		return nil, nil, apperr.New(apperr.CodeInvalidInput, "subtitle end time must be after start time")
	}

	words, err := collectSubtitleWords(resp, opts)
	if err != nil {
		return nil, nil, err
	}

	cues := make([]SubtitleCue, 0)
	var current subtitleCueBuilder
	flush := func() {
		if !current.HasWords {
			return
		}
		text := strings.TrimSpace(current.Text.String())
		if text == "" {
			current = subtitleCueBuilder{}
			return
		}
		end := current.EndSeconds
		if end <= current.StartSeconds {
			end = current.StartSeconds + minSubtitleCueDurationSecs
		}
		lines := wrapSubtitleLines(subtitleDisplayText(text, current.SpeakerLabel, opts), opts.MaxLineChars)
		if len(lines) == 0 {
			current = subtitleCueBuilder{}
			return
		}
		cues = append(cues, SubtitleCue{
			StartSeconds: current.StartSeconds,
			EndSeconds:   end,
			Lines:        lines,
			SpeakerLabel: current.SpeakerLabel,
		})
		current = subtitleCueBuilder{}
	}

	for _, word := range words {
		if current.HasWords && shouldSplitSubtitleCue(current, word, opts) {
			flush()
		}
		if !current.HasWords {
			current.StartSeconds = word.StartSeconds
			current.EndSeconds = word.EndSeconds
			current.SpeakerKey = word.SpeakerKey
			current.SpeakerLabel = word.SpeakerLabel
			current.HasWords = true
		}
		appendToken(&current.Text, word.Text, word.Type)
		if word.EndSeconds > current.EndSeconds {
			current.EndSeconds = word.EndSeconds
		}
	}
	flush()

	if len(cues) == 0 {
		return nil, nil, apperr.New(apperr.CodeNotFound, "transcript does not include subtitle cues with word-level timing")
	}
	return cues, subtitleCueSpeakerLabels(cues), nil
}

func subtitleOptionsWithDefaults(opts SubtitleOptions) SubtitleOptions {
	if opts.MaxLineChars <= 0 {
		opts.MaxLineChars = defaultSubtitleMaxLineChars
	}
	if opts.MaxLines <= 0 {
		opts.MaxLines = defaultSubtitleMaxLines
	}
	if opts.MaxCueDurationSeconds <= 0 {
		opts.MaxCueDurationSeconds = defaultSubtitleMaxCueDurationSecs
	}
	if opts.SilenceGapSeconds <= 0 {
		opts.SilenceGapSeconds = defaultSubtitleSilenceGapSecs
	}
	return opts
}

func collectSubtitleWords(resp *elevenlabs.Transcript, opts SubtitleOptions) ([]subtitleWord, error) {
	if resp == nil {
		return nil, apperr.New(apperr.CodeNotFound, "transcript does not include word-level timing")
	}

	chunks := resp.Chunks()
	labels := subtitleSpeakerLabels(chunks, opts.SpeakerNames)
	words := make([]subtitleWord, 0)
	var hasTimedWords bool
	order := 0

	for _, chunk := range chunks {
		for _, word := range chunk.Words {
			order++
			if word.Text == "" || word.Type == "spacing" {
				continue
			}
			if word.Start == nil {
				continue
			}
			hasTimedWords = true

			start := *word.Start
			end := start
			if word.End != nil {
				end = *word.End
			}
			if end < start {
				end = start
			}
			if opts.StartSeconds != nil && end <= *opts.StartSeconds {
				continue
			}
			if opts.EndSeconds != nil && start >= *opts.EndSeconds {
				continue
			}
			if opts.StartSeconds != nil && start < *opts.StartSeconds {
				start = *opts.StartSeconds
			}
			if opts.EndSeconds != nil && end > *opts.EndSeconds {
				end = *opts.EndSeconds
			}

			start -= opts.TimeOffsetSeconds
			end -= opts.TimeOffsetSeconds
			if start < 0 {
				start = 0
			}
			if end < start {
				end = start
			}

			key := subtitleWordSpeakerKey(chunk, word)
			words = append(words, subtitleWord{
				Text:         word.Text,
				Type:         word.Type,
				StartSeconds: start,
				EndSeconds:   end,
				SpeakerKey:   key,
				SpeakerLabel: labels[key],
				Order:        order,
			})
		}
	}

	if len(words) == 0 {
		if hasTimedWords {
			return nil, apperr.New(apperr.CodeNotFound, "selected subtitle range does not include timed transcript words")
		}
		return nil, apperr.New(apperr.CodeNotFound, "transcript does not include word-level timing")
	}

	sort.SliceStable(words, func(i, j int) bool {
		if words[i].StartSeconds == words[j].StartSeconds {
			return words[i].Order < words[j].Order
		}
		return words[i].StartSeconds < words[j].StartSeconds
	})
	return words, nil
}

func subtitleSpeakerLabels(chunks []elevenlabs.Transcript, names []string) map[string]string {
	labels := make(map[string]string)
	for _, chunk := range chunks {
		for _, word := range chunk.Words {
			key := subtitleWordSpeakerKey(chunk, word)
			if key == "" {
				continue
			}
			if _, ok := labels[key]; ok {
				continue
			}
			if word.ChannelIndex != nil {
				labels[key] = subtitleChannelLabel(*word.ChannelIndex, names)
				continue
			}
			if chunk.ChannelIndex != nil {
				labels[key] = subtitleChannelLabel(*chunk.ChannelIndex, names)
				continue
			}
			if len(labels) < len(names) {
				labels[key] = names[len(labels)]
				continue
			}
			switch strings.ToLower(word.SpeakerID) {
			case "agent":
				labels[key] = "Agent"
			case "customer":
				labels[key] = "Customer"
			default:
				labels[key] = fmt.Sprintf("Speaker %d", len(labels)+1)
			}
		}
	}
	return labels
}

func subtitleChannelLabel(index int, names []string) string {
	if index >= 0 && index < len(names) {
		return names[index]
	}
	return fmt.Sprintf("Channel %d", index)
}

func subtitleWordSpeakerKey(chunk elevenlabs.Transcript, word elevenlabs.TranscriptWord) string {
	if key := wordSpeakerKey(word); key != "" {
		return key
	}
	if chunk.ChannelIndex != nil {
		return fmt.Sprintf("channel:%d", *chunk.ChannelIndex)
	}
	return ""
}

func shouldSplitSubtitleCue(current subtitleCueBuilder, word subtitleWord, opts SubtitleOptions) bool {
	if current.SpeakerKey != "" && word.SpeakerKey != "" && current.SpeakerKey != word.SpeakerKey {
		return true
	}
	if word.StartSeconds-current.EndSeconds > opts.SilenceGapSeconds {
		return true
	}
	if word.EndSeconds-current.StartSeconds > opts.MaxCueDurationSeconds {
		return true
	}
	if subtitleCandidateExceedsLines(current, word, opts) {
		return true
	}
	return false
}

func subtitleCandidateExceedsLines(current subtitleCueBuilder, word subtitleWord, opts SubtitleOptions) bool {
	if !current.HasWords || current.Text.Len() == 0 {
		return false
	}
	var candidate strings.Builder
	candidate.WriteString(current.Text.String())
	appendToken(&candidate, word.Text, word.Type)
	display := subtitleDisplayText(strings.TrimSpace(candidate.String()), current.SpeakerLabel, opts)
	return len(wrapSubtitleLines(display, opts.MaxLineChars)) > opts.MaxLines
}

func subtitleDisplayText(text, speakerLabel string, opts SubtitleOptions) string {
	if opts.HideSpeakerLabels || speakerLabel == "" {
		return text
	}
	return speakerLabel + ": " + text
}

func wrapSubtitleLines(text string, maxChars int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if maxChars <= 0 {
		maxChars = defaultSubtitleMaxLineChars
	}

	parts := strings.Fields(text)
	if len(parts) == 0 {
		return nil
	}
	lines := make([]string, 0)
	current := ""
	for _, part := range parts {
		if current == "" {
			current = part
			continue
		}
		if utf8.RuneCountInString(current)+1+utf8.RuneCountInString(part) <= maxChars {
			current += " " + part
			continue
		}
		lines = append(lines, current)
		current = part
	}
	if current != "" {
		lines = append(lines, current)
	}
	return lines
}

func subtitleCueSpeakerLabels(cues []SubtitleCue) []string {
	labels := make([]string, 0)
	seen := make(map[string]struct{})
	for _, cue := range cues {
		if cue.SpeakerLabel == "" {
			continue
		}
		if _, ok := seen[cue.SpeakerLabel]; ok {
			continue
		}
		seen[cue.SpeakerLabel] = struct{}{}
		labels = append(labels, cue.SpeakerLabel)
	}
	return labels
}

func renderSRT(cues []SubtitleCue) string {
	var b strings.Builder
	for i, cue := range cues {
		fmt.Fprintf(&b, "%d\n", i+1)
		fmt.Fprintf(&b, "%s --> %s\n", formatSubtitleTimestamp(cue.StartSeconds, ','), formatSubtitleTimestamp(cue.EndSeconds, ','))
		for _, line := range cue.Lines {
			fmt.Fprintln(&b, line)
		}
		fmt.Fprintln(&b)
	}
	return b.String()
}

func renderVTT(cues []SubtitleCue) string {
	var b strings.Builder
	fmt.Fprintln(&b, "WEBVTT")
	fmt.Fprintln(&b)
	for _, cue := range cues {
		fmt.Fprintf(&b, "%s --> %s\n", formatSubtitleTimestamp(cue.StartSeconds, '.'), formatSubtitleTimestamp(cue.EndSeconds, '.'))
		for _, line := range cue.Lines {
			fmt.Fprintln(&b, html.EscapeString(line))
		}
		fmt.Fprintln(&b)
	}
	return b.String()
}

func formatSubtitleTimestamp(seconds float64, separator rune) string {
	if seconds < 0 {
		seconds = 0
	}
	totalMillis := int64(math.Round(seconds * 1000))
	millis := totalMillis % 1000
	totalSeconds := totalMillis / 1000
	hours := totalSeconds / 3600
	minutes := (totalSeconds % 3600) / 60
	secs := totalSeconds % 60
	return fmt.Sprintf("%02d:%02d:%02d%c%03d", hours, minutes, secs, separator, millis)
}
