package jobstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestJobKeyUsesUserNamespaceNotAPIKey(t *testing.T) {
	req := RemoteRequest{
		Model:                 "scribe_v2",
		Diarize:               true,
		Speakers:              2,
		Keyterms:              []string{"Podscribe", "Emilio"},
		TagAudioEvents:        true,
		TimestampsGranularity: "word",
	}
	requestHash, err := RequestHash(req)
	if err != nil {
		t.Fatalf("RequestHash() error = %v", err)
	}
	audioHash := "audio-sha"

	got1, err := JobKey("https://api.elevenlabs.io/", UserNamespace("user_123"), audioHash, requestHash)
	if err != nil {
		t.Fatalf("JobKey() error = %v", err)
	}
	got2, err := JobKey("https://api.elevenlabs.io", UserNamespace("user_123"), audioHash, requestHash)
	if err != nil {
		t.Fatalf("JobKey() error = %v", err)
	}
	if got1 != got2 {
		t.Fatalf("job key changed for equivalent base URL: %q != %q", got1, got2)
	}

	otherUser, err := JobKey("https://api.elevenlabs.io", UserNamespace("user_456"), audioHash, requestHash)
	if err != nil {
		t.Fatalf("JobKey(other user) error = %v", err)
	}
	if otherUser == got1 {
		t.Fatal("job key did not change for different user namespace")
	}
}

func TestPathRejectsUnsafeJobKeys(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	for _, jobKey := range []string{
		"../outside",
		`..\outside`,
		"nested/job",
		"job key",
		"job.json",
	} {
		t.Run(jobKey, func(t *testing.T) {
			if _, err := Path(jobKey); err == nil {
				t.Fatalf("Path(%q) error = nil, want invalid job key", jobKey)
			}
		})
	}

	if _, err := Path("subtitle-cache_123"); err != nil {
		t.Fatalf("Path(valid key) error = %v", err)
	}
}

func TestRequestHashNormalizesKeytermOrder(t *testing.T) {
	base := RemoteRequest{
		Model:                 "scribe_v2",
		FileFormat:            "other",
		UploadName:            "episode.mp3",
		Diarize:               true,
		Speakers:              2,
		Keyterms:              []string{"Emilio", "Podscribe"},
		TagAudioEvents:        true,
		TimestampsGranularity: "word",
	}
	reordered := base
	reordered.Keyterms = []string{" Podscribe ", "Emilio"}

	got, err := RequestHash(base)
	if err != nil {
		t.Fatalf("RequestHash() error = %v", err)
	}
	want, err := RequestHash(reordered)
	if err != nil {
		t.Fatalf("RequestHash(reordered) error = %v", err)
	}
	if got != want {
		t.Fatalf("request hash changed for reordered keyterms: %q != %q", got, want)
	}

	changed := base
	changed.Speakers = 3
	changedHash, err := RequestHash(changed)
	if err != nil {
		t.Fatalf("RequestHash(changed) error = %v", err)
	}
	if changedHash == got {
		t.Fatal("request hash did not change for remote parameter change")
	}

	multiChannel := base
	multiChannel.UseMultiChannel = true
	multiChannel.MultichannelOutputStyle = "combined"
	multiChannelHash, err := RequestHash(multiChannel)
	if err != nil {
		t.Fatalf("RequestHash(multiChannel) error = %v", err)
	}
	if multiChannelHash == got {
		t.Fatal("request hash did not change for multichannel transcription")
	}

	pcm := base
	pcm.FileFormat = "pcm_s16le_16"
	pcmHash, err := RequestHash(pcm)
	if err != nil {
		t.Fatalf("RequestHash(pcm) error = %v", err)
	}
	if pcmHash == got {
		t.Fatal("request hash did not change for file format")
	}

	differentName := base
	differentName.UploadName = "episode.mp4"
	differentNameHash, err := RequestHash(differentName)
	if err != nil {
		t.Fatalf("RequestHash(differentName) error = %v", err)
	}
	if differentNameHash == got {
		t.Fatal("request hash did not change for provider-visible upload name")
	}
}

func TestJobKeyUsesPreparedMediaInputContract(t *testing.T) {
	got, err := JobKey("https://api.elevenlabs.io", UserNamespace("user_123"), "media-sha", "request-sha")
	if err != nil {
		t.Fatalf("JobKey() error = %v", err)
	}
	legacy, err := HashJSON(struct {
		Version          string `json:"version"`
		BaseURL          string `json:"base_url"`
		AccountNamespace string `json:"account_namespace"`
		AudioSHA256      string `json:"audio_sha256"`
		RequestHash      string `json:"request_hash"`
	}{
		Version:          "podscribe:v1",
		BaseURL:          "https://api.elevenlabs.io",
		AccountNamespace: UserNamespace("user_123"),
		AudioSHA256:      "media-sha",
		RequestHash:      "request-sha",
	})
	if err != nil {
		t.Fatalf("HashJSON(legacy) error = %v", err)
	}
	if got == legacy {
		t.Fatal("prepared-media job key collides with legacy preprocessing contract")
	}
}

func TestLoadReadsLegacyMultitrackMetadata(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path, err := Path("legacy-tracks")
	if err != nil {
		t.Fatalf("Path() error = %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	legacy := map[string]any{
		"schema_version": 1,
		"job_key":        "legacy-tracks",
		"status":         StatusCompleted,
		"input_tracks": []map[string]any{
			{"name": "Host", "path": "host.wav"},
			{"name": "Guest", "path": "guest.wav", "offset_nanos": 500000000},
		},
	}
	b, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	record, found, err := Load("legacy-tracks")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !found || len(record.InputTracks) != 2 || record.InputTracks[1].Name != "Guest" || record.InputTracks[1].OffsetNanos != 500000000 {
		t.Fatalf("legacy record = %+v", record)
	}
}

func TestReadSeekerSHA256RewindsInput(t *testing.T) {
	reader := bytes.NewReader([]byte("prepared media"))
	if _, err := reader.Seek(5, 0); err != nil {
		t.Fatalf("Seek() error = %v", err)
	}
	got, err := ReadSeekerSHA256(reader)
	if err != nil {
		t.Fatalf("ReadSeekerSHA256() error = %v", err)
	}
	sum := sha256.Sum256([]byte("prepared media"))
	want := hex.EncodeToString(sum[:])
	if got != want {
		t.Fatalf("hash = %q, want %q", got, want)
	}
	b, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("ReadAll() error = %v", err)
	}
	if string(b) != "prepared media" {
		t.Fatalf("rewound input = %q", b)
	}
}

func TestSaveWritesPrivateCacheFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	path, err := Save(Record{
		JobKey:           "abc123",
		Status:           StatusPending,
		AccountNamespace: UserNamespace("user_123"),
		BaseURL:          "https://api.elevenlabs.io",
		AudioSHA256:      "audio",
		RequestHash:      "request",
		RemoteRequest: RemoteRequest{
			Model:                 "scribe_v2",
			TagAudioEvents:        true,
			TimestampsGranularity: "word",
		},
	})
	if err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if path != filepath.Join(os.Getenv("HOME"), ".podscribe", "jobs", "v1", "abc123.json") {
		t.Fatalf("path = %q", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat cache file: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("cache file permissions = %o, want 0600", got)
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatalf("stat cache dir: %v", err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("cache dir permissions = %o, want 0700", got)
	}
}

func TestFindCompletedByPathMatchesStoredPaths(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	audio := filepath.Join(dir, "episode.mp3")
	out := filepath.Join(dir, "episode.transcript.md")
	raw := filepath.Join(dir, "episode.json")

	if _, err := Save(Record{
		JobKey:        "completed",
		Status:        StatusCompleted,
		SourcePath:    audio,
		OutputPath:    out,
		RawOutputPath: raw,
	}); err != nil {
		t.Fatalf("Save(completed) error = %v", err)
	}
	if _, err := Save(Record{
		JobKey:     "pending",
		Status:     StatusPending,
		SourcePath: audio,
	}); err != nil {
		t.Fatalf("Save(pending) error = %v", err)
	}

	for _, path := range []string{audio, out, raw} {
		matches, err := FindCompletedByPath(path)
		if err != nil {
			t.Fatalf("FindCompletedByPath(%q) error = %v", path, err)
		}
		if len(matches) != 1 || matches[0].Record.JobKey != "completed" {
			t.Fatalf("FindCompletedByPath(%q) = %+v, want completed record", path, matches)
		}
	}
}

func TestFindCompletedByPathMatchesRelativeAndAbsolutePaths(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	previousDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd() error = %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Chdir(%q) error = %v", dir, err)
	}
	defer func() {
		if err := os.Chdir(previousDir); err != nil {
			t.Fatalf("restore cwd: %v", err)
		}
	}()

	if _, err := Save(Record{
		JobKey:     "relative",
		Status:     StatusCompleted,
		OutputPath: "episode.transcript.md",
	}); err != nil {
		t.Fatalf("Save(relative) error = %v", err)
	}

	matches, err := FindCompletedByPath(filepath.Join(dir, "episode.transcript.md"))
	if err != nil {
		t.Fatalf("FindCompletedByPath() error = %v", err)
	}
	if len(matches) != 1 || matches[0].Record.JobKey != "relative" {
		t.Fatalf("FindCompletedByPath() = %+v, want relative record", matches)
	}
}
