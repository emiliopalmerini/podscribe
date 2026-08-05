package jobstore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	sdk "github.com/emiliopalmerini/elevenlabs-go/elevenlabs"
)

var (
	benchmarkRecordSink  Record
	benchmarkEntriesSink []Entry
	benchmarkStringSink  string
)

func BenchmarkLoadCompletedRecord(b *testing.B) {
	for _, words := range []int{1_000, 20_000, 100_000} {
		b.Run(fmt.Sprintf("words=%d", words), func(b *testing.B) {
			setJobstoreBenchmarkHome(b)
			raw := benchmarkRawTranscript(b, words)
			benchmarkCacheRecord(b, "benchmark-load", "episode.mp3", raw)
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))

			for b.Loop() {
				record, found, err := Load("benchmark-load")
				if err != nil {
					b.Fatal(err)
				}
				if !found {
					b.Fatal("benchmark cache record was not found")
				}
				benchmarkRecordSink = record
			}
		})
	}
}

func BenchmarkSaveCompletedRecord(b *testing.B) {
	for _, words := range []int{1_000, 20_000, 100_000} {
		b.Run(fmt.Sprintf("words=%d", words), func(b *testing.B) {
			setJobstoreBenchmarkHome(b)
			raw := benchmarkRawTranscript(b, words)
			record := Record{
				JobKey:           "benchmark-save",
				Status:           StatusCompleted,
				AttemptID:        "benchmark-attempt",
				AccountNamespace: "benchmark",
				BaseURL:          "https://api.elevenlabs.io",
				AudioSHA256:      "benchmark-media",
				RequestHash:      "benchmark-request",
				SourcePath:       "episode.mp3",
				RawResponse:      append([]byte(nil), raw...),
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))

			for b.Loop() {
				if _, err := Save(record); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkListCompletedRecords(b *testing.B) {
	for _, records := range []int{1, 10, 100} {
		b.Run(fmt.Sprintf("records=%d", records), func(b *testing.B) {
			_, totalBytes := benchmarkCacheRecords(b, records, 1_000)
			b.ReportAllocs()
			b.SetBytes(totalBytes)

			for b.Loop() {
				entries, err := List()
				if err != nil {
					b.Fatal(err)
				}
				benchmarkEntriesSink = entries
			}
		})
	}
}

func BenchmarkFindCompletedByPath(b *testing.B) {
	for _, records := range []int{1, 10, 100, 1_000} {
		b.Run(fmt.Sprintf("records=%d", records), func(b *testing.B) {
			target, totalBytes := benchmarkCacheRecords(b, records, 1_000)
			matches, err := FindCompletedByPath(target)
			if err != nil {
				b.Fatal(err)
			}
			if len(matches) != 1 {
				b.Fatalf("FindCompletedByPath() matches = %d, want 1", len(matches))
			}
			b.ReportAllocs()
			b.SetBytes(totalBytes)

			for b.Loop() {
				entries, err := FindCompletedByPath(target)
				if err != nil {
					b.Fatal(err)
				}
				benchmarkEntriesSink = entries
			}
		})
	}
}

func BenchmarkFindCompletedByPathMiss(b *testing.B) {
	for _, records := range []int{100, 1_000} {
		b.Run(fmt.Sprintf("records=%d", records), func(b *testing.B) {
			_, totalBytes := benchmarkCacheRecords(b, records, 1_000)
			matches, err := FindCompletedByPath(filepath.Join("media", "missing.mp3"))
			if err != nil {
				b.Fatal(err)
			}
			if len(matches) != 0 {
				b.Fatalf("FindCompletedByPath(missing) matches = %d, want 0", len(matches))
			}
			b.ReportAllocs()
			b.SetBytes(totalBytes)

			for b.Loop() {
				entries, err := FindCompletedByPath(filepath.Join("media", "missing.mp3"))
				if err != nil {
					b.Fatal(err)
				}
				benchmarkEntriesSink = entries
			}
		})
	}
}

func BenchmarkClaimContention(b *testing.B) {
	for _, workers := range []int{2, 8, 16} {
		b.Run(fmt.Sprintf("workers=%d", workers), func(b *testing.B) {
			setJobstoreBenchmarkHome(b)
			failed := Record{JobKey: "benchmark-claim", Status: StatusFailed, AttemptID: "previous-attempt"}
			if _, err := Save(failed); err != nil {
				b.Fatal(err)
			}
			type result struct {
				claimed bool
				err     error
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				results := make(chan result, workers)
				for range workers {
					go func() {
						_, claimed, err := Claim(Record{JobKey: failed.JobKey, Status: StatusPending, AttemptID: "benchmark-attempt"})
						results <- result{claimed: claimed, err: err}
					}()
				}
				winners := 0
				for range workers {
					result := <-results
					if result.err != nil {
						b.Fatal(result.err)
					}
					if result.claimed {
						winners++
					}
				}
				if winners != 1 {
					b.Fatalf("Claim() winners = %d, want 1", winners)
				}
				b.StopTimer()
				if _, err := Save(failed); err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
			}
			b.StopTimer()
			b.ReportMetric(float64(workers), "contenders/op")
		})
	}
}

func BenchmarkReadSeekerSHA256(b *testing.B) {
	for _, size := range []int{1 << 20, 64 << 20} {
		b.Run(fmt.Sprintf("bytes=%d", size), func(b *testing.B) {
			payload := bytes.Repeat([]byte("podscribe"), size/len("podscribe")+1)[:size]
			b.ReportAllocs()
			b.SetBytes(int64(len(payload)))

			for b.Loop() {
				hash, err := ReadSeekerSHA256(bytes.NewReader(payload))
				if err != nil {
					b.Fatal(err)
				}
				benchmarkStringSink = hash
			}
		})
	}
}

func benchmarkCacheRecords(b *testing.B, recordCount, wordCount int) (string, int64) {
	b.Helper()
	setJobstoreBenchmarkHome(b)
	raw := benchmarkRawTranscript(b, wordCount)
	target := ""
	var totalBytes int64
	for i := range recordCount {
		jobKey := fmt.Sprintf("benchmark-%03d", i)
		sourcePath := filepath.Join("media", fmt.Sprintf("episode-%03d.mp3", i))
		path := benchmarkCacheRecord(b, jobKey, sourcePath, raw)
		info, err := os.Stat(path)
		if err != nil {
			b.Fatal(err)
		}
		totalBytes += info.Size()
		target = sourcePath
	}
	return target, totalBytes
}

func benchmarkCacheRecord(b *testing.B, jobKey, sourcePath string, raw []byte) string {
	b.Helper()
	path, err := Save(Record{
		JobKey:           jobKey,
		Status:           StatusCompleted,
		AttemptID:        "benchmark-attempt",
		AccountNamespace: "benchmark",
		BaseURL:          "https://api.elevenlabs.io",
		AudioSHA256:      "benchmark-media",
		RequestHash:      "benchmark-request",
		SourcePath:       sourcePath,
		RawResponse:      append([]byte(nil), raw...),
	})
	if err != nil {
		b.Fatal(err)
	}
	return path
}

func benchmarkRawTranscript(b *testing.B, wordCount int) []byte {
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

func setJobstoreBenchmarkHome(b *testing.B) string {
	b.Helper()
	home := b.TempDir()
	b.Setenv("HOME", home)
	b.Setenv("USERPROFILE", home)
	return home
}
