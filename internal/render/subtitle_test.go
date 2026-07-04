package render

import (
	"strings"
	"testing"

	"github.com/emiliopalmerini/elevenlabs-go/elevenlabs"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
)

func TestSubtitleRendersSpeakerAwareSRTAndVTT(t *testing.T) {
	start0, end0 := 1.2, 1.4
	start1, end1 := 1.5, 1.8
	start2, end2 := 2.5, 2.8
	transcript := &elevenlabs.Transcript{
		Words: []elevenlabs.TranscriptWord{
			{Text: "Hello", Type: "word", Start: &start0, End: &end0, SpeakerID: "speaker_0"},
			{Text: "world.", Type: "word", Start: &start1, End: &end1, SpeakerID: "speaker_0"},
			{Text: "Thanks!", Type: "word", Start: &start2, End: &end2, SpeakerID: "speaker_1"},
		},
	}
	opts := SubtitleOptions{SpeakerNames: []string{"Emilio", "Guest"}}

	srt, err := Subtitle(transcript, SubtitleFormatSRT, opts)
	if err != nil {
		t.Fatalf("Subtitle(SRT) error = %v", err)
	}
	wantSRT := "1\n" +
		"00:00:01,200 --> 00:00:01,800\n" +
		"Emilio: Hello world.\n\n" +
		"2\n" +
		"00:00:02,500 --> 00:00:02,800\n" +
		"Guest: Thanks!\n\n"
	if srt.Content != wantSRT {
		t.Fatalf("SRT content = %q, want %q", srt.Content, wantSRT)
	}
	if strings.Join(srt.SpeakerLabels, "|") != "Emilio|Guest" {
		t.Fatalf("speaker labels = %#v, want Emilio and Guest", srt.SpeakerLabels)
	}

	vtt, err := Subtitle(transcript, SubtitleFormatVTT, opts)
	if err != nil {
		t.Fatalf("Subtitle(VTT) error = %v", err)
	}
	for _, want := range []string{
		"WEBVTT\n\n",
		"00:00:01.200 --> 00:00:01.800",
		"Emilio: Hello world.",
		"00:00:02.500 --> 00:00:02.800",
		"Guest: Thanks!",
	} {
		if !strings.Contains(vtt.Content, want) {
			t.Fatalf("VTT missing %q\n%s", want, vtt.Content)
		}
	}
}

func TestSubtitleWrapsAndSplitsReadableLines(t *testing.T) {
	words := timedWords("This subtitle line should wrap neatly across words")

	result, err := Subtitle(&elevenlabs.Transcript{Words: words}, SubtitleFormatSRT, SubtitleOptions{
		HideSpeakerLabels: true,
		MaxLineChars:      18,
		MaxLines:          2,
	})
	if err != nil {
		t.Fatalf("Subtitle() error = %v", err)
	}
	if len(result.Cues) < 2 {
		t.Fatalf("cue count = %d, want wrapping to split into multiple cues\n%s", len(result.Cues), result.Content)
	}
	for _, cue := range result.Cues {
		if len(cue.Lines) > 2 {
			t.Fatalf("cue lines = %#v, want at most 2", cue.Lines)
		}
		for _, line := range cue.Lines {
			if len([]rune(line)) > 18 {
				t.Fatalf("line = %q, want at most 18 chars", line)
			}
		}
	}
}

func TestSubtitleFiltersAndRebasesClipRange(t *testing.T) {
	beforeStart, beforeEnd := 10.0, 10.2
	clipStart, clipEnd := 10.7, 11.0
	textStart, textEnd := 11.1, 11.4
	afterStart, afterEnd := 12.0, 12.2
	rangeStart, rangeEnd := 10.5, 12.0

	result, err := Subtitle(&elevenlabs.Transcript{
		Words: []elevenlabs.TranscriptWord{
			{Text: "Before", Type: "word", Start: &beforeStart, End: &beforeEnd},
			{Text: "Clip", Type: "word", Start: &clipStart, End: &clipEnd},
			{Text: "text.", Type: "word", Start: &textStart, End: &textEnd},
			{Text: "After", Type: "word", Start: &afterStart, End: &afterEnd},
		},
	}, SubtitleFormatSRT, SubtitleOptions{
		HideSpeakerLabels: true,
		StartSeconds:      &rangeStart,
		EndSeconds:        &rangeEnd,
		TimeOffsetSeconds: rangeStart,
	})
	if err != nil {
		t.Fatalf("Subtitle() error = %v", err)
	}
	want := "1\n00:00:00,200 --> 00:00:00,900\nClip text.\n\n"
	if result.Content != want {
		t.Fatalf("clip SRT = %q, want %q", result.Content, want)
	}
}

func TestSubtitleRejectsMissingWordTiming(t *testing.T) {
	_, err := Subtitle(&elevenlabs.Transcript{
		Text:  "Hello world.",
		Words: []elevenlabs.TranscriptWord{{Text: "Hello", Type: "word"}},
	}, SubtitleFormatSRT, SubtitleOptions{})
	if err == nil {
		t.Fatal("Subtitle() error = nil, want missing timing error")
	}
	if apperr.Code(err) != apperr.CodeNotFound {
		t.Fatalf("error code = %q, want not_found", apperr.Code(err))
	}
}

func timedWords(text string) []elevenlabs.TranscriptWord {
	parts := strings.Fields(text)
	words := make([]elevenlabs.TranscriptWord, 0, len(parts))
	for i, part := range parts {
		start := float64(i) * 0.4
		end := start + 0.3
		if i == len(parts)-1 {
			part += "."
		}
		words = append(words, elevenlabs.TranscriptWord{Text: part, Type: "word", Start: &start, End: &end})
	}
	return words
}
