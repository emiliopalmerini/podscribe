package transcriptedit

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/emiliopalmerini/elevenlabs-go/elevenlabs"
	"github.com/emiliopalmerini/podscribe/internal/apperr"
	"github.com/emiliopalmerini/podscribe/internal/media"
)

type Document struct {
	JobKey string
	Tokens []string
}

type Options struct {
	TrimOuterMedia   bool
	MaxPauseDistance time.Duration
}

type Plan struct {
	JobKey                string        `json:"job_key,omitempty"`
	DurationSeconds       float64       `json:"duration_seconds"`
	OutputDurationSeconds float64       `json:"output_duration_seconds"`
	SourceWords           int           `json:"source_words"`
	RetainedWords         int           `json:"retained_words"`
	DeletedWords          int           `json:"deleted_words"`
	RetainedSlices        []media.Slice `json:"retained_slices"`
	DeletedSlices         []media.Slice `json:"deleted_slices"`
}

type sourceToken struct {
	value     string
	wordIndex int
}

type timedWord struct {
	start    float64
	end      float64
	retained bool
}

type timedGroup struct {
	start    float64
	end      float64
	retained bool
}

var (
	jobKeyPattern    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	leadingTimestamp = regexp.MustCompile(`^\s*\[(?:--:--:--|\d{1,2}:\d{2}:\d{2}(?:[.,]\d{1,3})?)\]\s*`)
	leadingSpeaker   = regexp.MustCompile(`^\s*[\p{L}\p{N}][\p{L}\p{N} ._'&-]{0,79}:\s+`)
)

func ParseMarkdown(data []byte) (Document, error) {
	text := strings.TrimPrefix(string(data), "\ufeff")
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return Document{}, apperr.New(apperr.CodeInvalidInput, "edited transcript is missing generated front matter")
	}

	frontMatterEnd := -1
	var jobKey string
	var diarized bool
	for i := 1; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "---" {
			frontMatterEnd = i
			break
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "diarized" {
			diarized = strings.EqualFold(strings.TrimSpace(value), "true")
			continue
		}
		if key != "job_key" {
			continue
		}
		if jobKey != "" {
			return Document{}, apperr.New(apperr.CodeInvalidInput, "edited transcript front matter contains duplicate job_key fields")
		}
		value = strings.TrimSpace(value)
		unquoted, err := strconv.Unquote(value)
		if err != nil || !jobKeyPattern.MatchString(unquoted) {
			return Document{}, apperr.New(apperr.CodeInvalidInput, "edited transcript job_key must be a quoted 64-character lowercase hexadecimal value")
		}
		jobKey = unquoted
	}
	if frontMatterEnd < 0 {
		return Document{}, apperr.New(apperr.CodeInvalidInput, "edited transcript front matter is not terminated")
	}

	transcriptStart := -1
	for i := frontMatterEnd + 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "## Transcript" {
			transcriptStart = i + 1
			break
		}
	}
	if transcriptStart < 0 {
		return Document{}, apperr.New(apperr.CodeInvalidInput, "edited transcript is missing the ## Transcript section")
	}

	var body strings.Builder
	for _, rawLine := range lines[transcriptStart:] {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "## ") {
			break
		}
		if strings.HasPrefix(line, "### Channel ") {
			continue
		}
		line = leadingTimestamp.ReplaceAllString(line, "")
		if diarized {
			line = leadingSpeaker.ReplaceAllString(line, "")
		}
		body.WriteString(line)
		body.WriteByte('\n')
	}
	return Document{JobKey: jobKey, Tokens: normalizeTokens(body.String())}, nil
}

func Build(doc Document, resp *elevenlabs.Transcript, opts Options) (Plan, error) {
	if opts.MaxPauseDistance < 0 {
		return Plan{}, apperr.New(apperr.CodeInvalidInput, "maximum pause distance must be greater than or equal to zero")
	}
	tokens, words, duration, err := sourceWords(resp)
	if err != nil {
		return Plan{}, err
	}
	matched, err := uniqueSubsequence(tokens, doc.Tokens)
	if err != nil {
		return Plan{}, err
	}

	retainedTokenCounts := make([]int, len(words))
	wordTokenCounts := make([]int, len(words))
	for i, token := range tokens {
		wordTokenCounts[token.wordIndex]++
		if matched[i] {
			retainedTokenCounts[token.wordIndex]++
		}
	}
	for i := range words {
		if retainedTokenCounts[i] != 0 && retainedTokenCounts[i] != wordTokenCounts[i] {
			return Plan{}, apperr.New(apperr.CodeInvalidInput, "edits must retain or delete whole words")
		}
		words[i].retained = retainedTokenCounts[i] == wordTokenCounts[i]
	}
	retainedWords := 0
	for _, word := range words {
		if word.retained {
			retainedWords++
		}
	}
	if retainedWords == 0 {
		return Plan{}, apperr.New(apperr.CodeInvalidInput, "edited transcript deletes every spoken word; retain at least one word")
	}

	retained, deleted, err := planRanges(words, duration, opts)
	if err != nil {
		return Plan{}, err
	}
	plan := Plan{
		JobKey:          doc.JobKey,
		DurationSeconds: duration,
		SourceWords:     len(words),
		RetainedSlices:  retained,
		DeletedSlices:   deleted,
	}
	for _, word := range words {
		if word.retained {
			plan.RetainedWords++
		} else {
			plan.DeletedWords++
		}
	}
	for _, span := range retained {
		plan.OutputDurationSeconds += span.EndSeconds - span.StartSeconds
	}
	return plan, nil
}

func sourceWords(resp *elevenlabs.Transcript) ([]sourceToken, []timedWord, float64, error) {
	if resp == nil {
		return nil, nil, 0, apperr.New(apperr.CodeNotFound, "cached transcript has no timed words")
	}
	var tokens []sourceToken
	var words []timedWord
	var duration float64
	if resp.AudioDurationSecs != nil {
		duration = *resp.AudioDurationSecs
	}
	for _, chunk := range resp.Chunks() {
		if chunk.AudioDurationSecs != nil && *chunk.AudioDurationSecs > duration {
			duration = *chunk.AudioDurationSecs
		}
		for _, word := range chunk.Words {
			values := normalizeTokens(word.Text)
			if len(values) == 0 {
				continue
			}
			if word.Start == nil || word.End == nil {
				return nil, nil, 0, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("cached transcript word %q is missing start or end timing", word.Text))
			}
			if *word.Start < 0 || *word.End < *word.Start || math.IsNaN(*word.Start) || math.IsNaN(*word.End) || math.IsInf(*word.Start, 0) || math.IsInf(*word.End, 0) {
				return nil, nil, 0, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("cached transcript word %q has invalid timing", word.Text))
			}
			wordIndex := len(words)
			words = append(words, timedWord{start: *word.Start, end: *word.End})
			for _, value := range values {
				tokens = append(tokens, sourceToken{value: value, wordIndex: wordIndex})
			}
			if *word.End > duration {
				duration = *word.End
			}
		}
	}
	if len(words) == 0 {
		return nil, nil, 0, apperr.New(apperr.CodeNotFound, "cached transcript has no timed words")
	}
	if duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return nil, nil, 0, apperr.New(apperr.CodeInvalidInput, "cached transcript has invalid media duration")
	}
	return tokens, words, duration, nil
}

func uniqueSubsequence(source []sourceToken, edited []string) ([]bool, error) {
	matched := make([]bool, len(source))
	if len(edited) == 0 {
		return matched, nil
	}
	left := make([]int, len(edited))
	position := 0
	for i, value := range edited {
		for position < len(source) && source[position].value != value {
			position++
		}
		if position == len(source) {
			return nil, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("edited transcript is not a deletion-only edit near %q; restore changed text or delete it", contextTokens(edited, i)))
		}
		left[i] = position
		position++
	}

	right := make([]int, len(edited))
	position = len(source) - 1
	for i := len(edited) - 1; i >= 0; i-- {
		for position >= 0 && source[position].value != edited[i] {
			position--
		}
		right[i] = position
		position--
	}
	for i := range left {
		if left[i] != right[i] {
			return nil, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("edited transcript matches multiple source locations near %q; restore more surrounding words", contextTokens(edited, i)))
		}
		matched[left[i]] = true
	}
	return matched, nil
}

func planRanges(words []timedWord, duration float64, opts Options) ([]media.Slice, []media.Slice, error) {
	timeline := append([]timedWord(nil), words...)
	sort.SliceStable(timeline, func(i, j int) bool {
		if timeline[i].start == timeline[j].start {
			return timeline[i].end < timeline[j].end
		}
		return timeline[i].start < timeline[j].start
	})
	groups := make([]timedGroup, 0, len(timeline))
	for _, word := range timeline {
		if len(groups) == 0 {
			groups = append(groups, timedGroup{start: word.start, end: word.end, retained: word.retained})
			continue
		}
		last := &groups[len(groups)-1]
		if word.start < last.end && word.retained != last.retained {
			return nil, nil, apperr.New(apperr.CodeInvalidInput, "retained and deleted words overlap in time; this edit cannot be represented as one shared media timeline")
		}
		if word.retained == last.retained {
			if word.end > last.end {
				last.end = word.end
			}
			continue
		}
		groups = append(groups, timedGroup{start: word.start, end: word.end, retained: word.retained})
	}

	initialRetained := !opts.TrimOuterMedia
	currentRetained := initialRetained
	position := 0.0
	var retained, deleted []media.Slice
	appendRange := func(end float64) {
		if end <= position {
			return
		}
		r := media.Slice{StartSeconds: position, EndSeconds: end}
		if currentRetained {
			retained = append(retained, r)
		} else {
			deleted = append(deleted, r)
		}
		position = end
	}

	for i, group := range groups {
		if group.retained == currentRetained {
			continue
		}
		var boundary float64
		maxPauseDistance := opts.MaxPauseDistance.Seconds()
		switch {
		case i == 0 && currentRetained:
			boundary = math.Max(0, group.start-maxPauseDistance)
		case i == 0:
			boundary = group.start
		default:
			previous := groups[i-1]
			gap := math.Max(0, group.start-previous.end)
			padding := math.Min(gap/2, maxPauseDistance)
			if previous.retained {
				boundary = previous.end + padding
			} else {
				boundary = group.start - padding
			}
		}
		appendRange(boundary)
		currentRetained = group.retained
	}

	finalRetained := !opts.TrimOuterMedia
	if currentRetained != finalRetained {
		last := groups[len(groups)-1]
		boundary := last.end
		if finalRetained {
			boundary = math.Min(duration, last.end+opts.MaxPauseDistance.Seconds())
		}
		appendRange(boundary)
		currentRetained = finalRetained
	}
	appendRange(duration)
	return retained, deleted, nil
}

func normalizeTokens(s string) []string {
	var tokens []string
	var b strings.Builder
	flush := func() {
		if b.Len() == 0 {
			return
		}
		tokens = append(tokens, b.String())
		b.Reset()
	}
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

func contextTokens(tokens []string, index int) string {
	start := index - 3
	if start < 0 {
		start = 0
	}
	end := index + 4
	if end > len(tokens) {
		end = len(tokens)
	}
	return strings.Join(tokens[start:end], " ")
}
