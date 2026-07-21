package transcriptedit

import (
	"strings"
	"testing"
	"time"

	"github.com/emiliopalmerini/elevenlabs-go/elevenlabs"
	"github.com/emiliopalmerini/podscribe/internal/media"
)

const testJobKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestParseMarkdownExtractsIdentityAndSpokenTokens(t *testing.T) {
	doc, err := ParseMarkdown([]byte("\ufeff---\r\n" +
		"title: \"Words outside the transcript\"\r\n" +
		"job_key: \"" + testJobKey + "\"\r\n" +
		"diarized: true\r\n" +
		"---\r\n\r\n" +
		"# Episode\r\n\r\n" +
		"## Transcript\r\n\r\n" +
		"### Channel 0\r\n\r\n" +
		"[00:00:01] Emilio: Hello, **WORLD!**\r\n\r\n" +
		"## Notes\r\n\r\nThese words are not spoken.\r\n"))
	if err != nil {
		t.Fatalf("ParseMarkdown() error = %v", err)
	}
	if doc.JobKey != testJobKey {
		t.Fatalf("JobKey = %q, want %q", doc.JobKey, testJobKey)
	}
	if got := strings.Join(doc.Tokens, " "); got != "hello world" {
		t.Fatalf("tokens = %q, want hello world", got)
	}
}

func TestParseMarkdownPreservesDialoguePrefixWhenNotDiarized(t *testing.T) {
	doc, err := ParseMarkdown([]byte("---\ndiarized: false\n---\n\n## Transcript\n\nQuestion: Why now?\n"))
	if err != nil {
		t.Fatalf("ParseMarkdown() error = %v", err)
	}
	if got := strings.Join(doc.Tokens, " "); got != "question why now" {
		t.Fatalf("tokens = %q, want dialogue prefix retained", got)
	}
}

func TestParseMarkdownAllowsLegacyTranscriptWithoutJobKey(t *testing.T) {
	doc, err := ParseMarkdown([]byte("---\ntitle: \"Episode\"\n---\n\n## Transcript\n\nHello world\n"))
	if err != nil {
		t.Fatalf("ParseMarkdown() error = %v", err)
	}
	if doc.JobKey != "" {
		t.Fatalf("JobKey = %q, want empty", doc.JobKey)
	}
}

func TestParseMarkdownRejectsUnsafeJobKey(t *testing.T) {
	_, err := ParseMarkdown([]byte("---\njob_key: \"../../jobs/example\"\n---\n\n## Transcript\n\nHello\n"))
	if err == nil || !strings.Contains(err.Error(), "job_key") {
		t.Fatalf("ParseMarkdown() error = %v, want job_key error", err)
	}
}

func TestBuildPlansDeletionOnlyEdit(t *testing.T) {
	duration := 5.0
	resp := transcriptWithWords(duration,
		testWord("alpha", 1.0, 1.3),
		testWord("remove", 2.0, 2.3),
		testWord("omega", 3.0, 3.3),
	)

	plan, err := Build(Document{JobKey: testJobKey, Tokens: []string{"alpha", "omega"}}, resp, Options{
		MaxPauseDistance: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	if plan.RetainedWords != 2 || plan.DeletedWords != 1 {
		t.Fatalf("word counts = retained %d deleted %d", plan.RetainedWords, plan.DeletedWords)
	}
	wantRetained := []media.Slice{{StartSeconds: 0, EndSeconds: 1.5}, {StartSeconds: 2.8, EndSeconds: 5}}
	assertRanges(t, plan.RetainedSlices, wantRetained)
	wantDeleted := []media.Slice{{StartSeconds: 1.5, EndSeconds: 2.8}}
	assertRanges(t, plan.DeletedSlices, wantDeleted)
	if plan.OutputDurationSeconds != 3.7 {
		t.Fatalf("OutputDurationSeconds = %v, want 3.7", plan.OutputDurationSeconds)
	}
}

func TestBuildTrimsOuterMedia(t *testing.T) {
	duration := 10.0
	resp := transcriptWithWords(duration,
		testWord("remove", 2.0, 2.5),
		testWord("keep", 4.0, 4.5),
		testWord("also", 6.0, 6.5),
		testWord("remove", 8.0, 8.5),
	)

	plan, err := Build(Document{Tokens: []string{"keep", "also"}}, resp, Options{
		TrimOuterMedia:   true,
		MaxPauseDistance: 250 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	assertRanges(t, plan.RetainedSlices, []media.Slice{{StartSeconds: 3.75, EndSeconds: 6.75}})
}

func TestBuildRejectsDeletingEverySpokenWord(t *testing.T) {
	resp := transcriptWithWords(3, testWord("hello", 1, 1.2))
	_, err := Build(Document{}, resp, Options{})
	if err == nil || !strings.Contains(err.Error(), "every spoken word") {
		t.Fatalf("Build() error = %v, want empty edit error", err)
	}
}

func TestBuildRejectsInsertedText(t *testing.T) {
	resp := transcriptWithWords(3, testWord("hello", 1, 1.2), testWord("world", 2, 2.2))
	_, err := Build(Document{Tokens: []string{"hello", "new", "world"}}, resp, Options{})
	if err == nil || !strings.Contains(err.Error(), "delet") {
		t.Fatalf("Build() error = %v, want deletion-only error", err)
	}
}

func TestBuildRejectsAmbiguousDeletion(t *testing.T) {
	resp := transcriptWithWords(3, testWord("again", 1, 1.2), testWord("again", 2, 2.2))
	_, err := Build(Document{Tokens: []string{"again"}}, resp, Options{})
	if err == nil || !strings.Contains(err.Error(), "multiple") {
		t.Fatalf("Build() error = %v, want ambiguity error", err)
	}
}

func TestBuildRejectsPartialTimedWord(t *testing.T) {
	resp := transcriptWithWords(3, testWord("New York", 1, 2))
	_, err := Build(Document{Tokens: []string{"new"}}, resp, Options{})
	if err == nil || !strings.Contains(err.Error(), "whole words") {
		t.Fatalf("Build() error = %v, want whole-word error", err)
	}
}

func TestBuildRejectsOpposingOverlappingWords(t *testing.T) {
	resp := transcriptWithWords(4, testWord("keep", 1, 3), testWord("remove", 2, 2.5))
	_, err := Build(Document{Tokens: []string{"keep"}}, resp, Options{})
	if err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("Build() error = %v, want overlap error", err)
	}
}

func TestBuildUsesChunkOrderForAlignmentAndTimelineOrderForRanges(t *testing.T) {
	duration := 5.0
	channel0, channel1 := 0, 1
	late := elevenlabs.Transcript{ChannelIndex: &channel1, Words: []elevenlabs.TranscriptWord{testWord("late", 3, 3.2)}}
	early := elevenlabs.Transcript{ChannelIndex: &channel0, Words: []elevenlabs.TranscriptWord{testWord("early", 1, 1.2)}}
	resp := &elevenlabs.Transcript{AudioDurationSecs: &duration, Transcripts: []elevenlabs.Transcript{late, early}}

	plan, err := Build(Document{Tokens: []string{"late"}}, resp, Options{})
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	if plan.RetainedWords != 1 || plan.DeletedWords != 1 {
		t.Fatalf("word counts = retained %d deleted %d", plan.RetainedWords, plan.DeletedWords)
	}
}

func transcriptWithWords(duration float64, words ...elevenlabs.TranscriptWord) *elevenlabs.Transcript {
	return &elevenlabs.Transcript{AudioDurationSecs: &duration, Words: words}
}

func testWord(text string, start, end float64) elevenlabs.TranscriptWord {
	return elevenlabs.TranscriptWord{Text: text, Type: "word", Start: &start, End: &end}
}

func assertRanges(t *testing.T, got, want []media.Slice) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("ranges = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("range %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
