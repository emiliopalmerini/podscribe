package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"testing"

	sdk "github.com/emiliopalmerini/elevenlabs-go/elevenlabs"
)

var (
	benchmarkTranscriptSink *sdk.Transcript
	benchmarkBytesSink      []byte
)

func BenchmarkTranscriptFromRaw(b *testing.B) {
	for _, words := range []int{1_000, 20_000, 100_000} {
		b.Run(fmt.Sprintf("words=%d", words), func(b *testing.B) {
			raw := benchmarkTranscriptJSON(b, words)
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))

			for b.Loop() {
				transcript, copied, err := transcriptFromRaw(raw, "benchmark")
				if err != nil {
					b.Fatal(err)
				}
				benchmarkTranscriptSink = transcript
				benchmarkBytesSink = copied
			}
		})
	}
}

func BenchmarkTranscriptJSON(b *testing.B) {
	for _, words := range []int{1_000, 20_000, 100_000} {
		b.Run(fmt.Sprintf("words=%d", words), func(b *testing.B) {
			raw := benchmarkTranscriptJSON(b, words)
			transcript, _, err := transcriptFromRaw(raw, "benchmark")
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))

			for b.Loop() {
				encoded, err := transcriptJSON(transcript)
				if err != nil {
					b.Fatal(err)
				}
				benchmarkBytesSink = encoded
			}
		})
	}
}

func BenchmarkReadTranscriptInput(b *testing.B) {
	for _, words := range []int{1_000, 20_000, 100_000} {
		b.Run(fmt.Sprintf("words=%d", words), func(b *testing.B) {
			raw := benchmarkTranscriptJSON(b, words)
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))

			for b.Loop() {
				transcript, _, err := readTranscriptInput(bytes.NewReader(raw), nil)
				if err != nil {
					b.Fatal(err)
				}
				benchmarkTranscriptSink = transcript
			}
		})
	}
}

func BenchmarkParseWebhookPayload(b *testing.B) {
	for _, words := range []int{1_000, 20_000, 100_000} {
		b.Run(fmt.Sprintf("words=%d", words), func(b *testing.B) {
			transcript := benchmarkTranscriptJSON(b, words)
			payload := append([]byte(`{"webhook_metadata":{"podscribe_job_key":"benchmark"},"data":`), transcript...)
			payload = append(payload, '}')
			b.ReportAllocs()
			b.SetBytes(int64(len(payload)))

			for b.Loop() {
				_, _, raw, err := parseWebhookPayload(payload)
				if err != nil {
					b.Fatal(err)
				}
				benchmarkBytesSink = raw
			}
		})
	}
}

func BenchmarkExecuteMarkdownRender(b *testing.B) {
	for _, words := range []int{1_000, 20_000} {
		b.Run(fmt.Sprintf("words=%d", words), func(b *testing.B) {
			raw := benchmarkTranscriptJSON(b, words)
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))

			for b.Loop() {
				err := Execute(
					context.Background(),
					[]string{"transcripts", "render", "--format", "markdown"},
					bytes.NewReader(raw),
					io.Discard,
					io.Discard,
					"benchmark",
				)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func benchmarkTranscriptJSON(b *testing.B, wordCount int) []byte {
	b.Helper()

	starts := make([]float64, wordCount)
	ends := make([]float64, wordCount)
	words := make([]sdk.TranscriptWord, wordCount)
	texts := []string{"Podscribe", "transcribes", "caffè", "and", "世界", "with", `quoted"words`, "reliably."}
	for i := range words {
		starts[i] = float64(i) * 0.42
		ends[i] = starts[i] + 0.35
		words[i] = sdk.TranscriptWord{
			Text:      texts[i%len(texts)],
			Type:      "word",
			Start:     &starts[i],
			End:       &ends[i],
			SpeakerID: fmt.Sprintf("speaker_%d", (i/50)%2),
			Logprob:   -0.125,
		}
	}
	duration := ends[len(ends)-1]
	raw, err := json.Marshal(&sdk.Transcript{
		Text:                "Synthetic multilingual transcript for stable benchmarks.",
		LanguageCode:        "en",
		LanguageProbability: 0.99,
		Words:               words,
		TranscriptionID:     "benchmark-transcript",
		AudioDurationSecs:   &duration,
	})
	if err != nil {
		b.Fatal(err)
	}
	return raw
}
