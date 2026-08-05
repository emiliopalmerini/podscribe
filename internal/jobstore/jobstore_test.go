package jobstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	setJobstoreTestHome(t)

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

func TestHashJSONMatchesStandardEncoding(t *testing.T) {
	value := map[string]any{
		"html":   "<podscribe>&",
		"nested": map[string]any{"z": 3, "a": true},
		"values": []any{"caffè", "世界", 1.25, nil},
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	wantSum := sha256.Sum256(encoded)
	want := hex.EncodeToString(wantSum[:])

	got, err := HashJSON(value)
	if err != nil {
		t.Fatalf("HashJSON() error = %v", err)
	}
	if got != want {
		t.Fatalf("HashJSON() = %q, want standard-library encoding hash %q", got, want)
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
	setJobstoreTestHome(t)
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
	setJobstoreTestHome(t)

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

func TestSaveWritesCompactCacheFile(t *testing.T) {
	setJobstoreTestHome(t)
	path, err := Save(Record{
		JobKey:      "compact-cache",
		Status:      StatusCompleted,
		RawResponse: []byte(`{"text":"hello","words":[]}`),
	})
	if err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	encoded, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if !bytes.HasSuffix(encoded, []byte("\n")) {
		t.Fatalf("cache file does not end in newline: %q", encoded)
	}
	if bytes.Contains(encoded, []byte("\n  \"")) {
		t.Fatalf("cache file is indented: %s", encoded)
	}
	loaded, found, err := Load("compact-cache")
	if err != nil || !found || !bytes.Equal(loaded.RawResponse, []byte(`{"text":"hello","words":[]}`)) {
		t.Fatalf("Load() = %+v, %t, %v", loaded, found, err)
	}
}

func TestLoadReadsIndentedCacheFile(t *testing.T) {
	setJobstoreTestHome(t)
	path, err := Path("indented-cache")
	if err != nil {
		t.Fatalf("Path() error = %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	encoded, err := json.MarshalIndent(Record{
		SchemaVersion: SchemaVersion,
		JobKey:        "indented-cache",
		Status:        StatusCompleted,
		RawResponse:   []byte(`{"text":"legacy"}`),
	}, "", "  ")
	if err != nil {
		t.Fatalf("MarshalIndent() error = %v", err)
	}
	if err := os.WriteFile(path, append(encoded, '\n'), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	record, found, err := Load("indented-cache")
	if err != nil || !found || record.Status != StatusCompleted {
		t.Fatalf("Load() = %+v, %t, %v", record, found, err)
	}
}

func TestClaimHasSingleWinnerForMissingAndFailedJobs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	const workers = 16
	type result struct {
		saved bool
		err   error
	}
	claimConcurrently := func() int {
		start := make(chan struct{})
		results := make(chan result, workers)
		for range workers {
			go func() {
				<-start
				_, saved, err := Claim(Record{JobKey: "claimed-job", Status: StatusPending})
				results <- result{saved: saved, err: err}
			}()
		}
		close(start)
		winners := 0
		for range workers {
			result := <-results
			if result.err != nil {
				t.Errorf("Claim() error = %v", result.err)
			}
			if result.saved {
				winners++
			}
		}
		return winners
	}
	if winners := claimConcurrently(); winners != 1 {
		t.Fatalf("Claim(missing) winners = %d, want 1", winners)
	}

	_, saved, err := Claim(Record{JobKey: "claimed-job", Status: StatusPending})
	if err != nil {
		t.Fatalf("Claim(pending) error = %v", err)
	}
	if saved {
		t.Fatal("Claim(pending) saved = true, want false")
	}
	if _, err := Save(Record{JobKey: "claimed-job", Status: StatusFailed}); err != nil {
		t.Fatalf("Save(failed) error = %v", err)
	}
	if winners := claimConcurrently(); winners != 1 {
		t.Fatalf("Claim(failed) winners = %d, want 1", winners)
	}
	record, found, err := Load("claimed-job")
	if err != nil || !found || record.Status != StatusPending {
		t.Fatalf("Load() = %+v, %t, %v; want pending winner", record, found, err)
	}
	root, err := Root()
	if err != nil {
		t.Fatalf("Root() error = %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("ReadDir() error = %v", err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("temporary cache file remains: %s", entry.Name())
		}
	}
}

func TestClaimHasSingleWinnerAcrossProcesses(t *testing.T) {
	home := t.TempDir()
	barrierDir := t.TempDir()
	startPath := filepath.Join(barrierDir, "start")
	const workers = 8
	commands := make([]*exec.Cmd, workers)
	outputs := make([]bytes.Buffer, workers)
	readyPaths := make([]string, workers)
	for i := range commands {
		readyPaths[i] = filepath.Join(barrierDir, fmt.Sprintf("ready-%d", i))
		commands[i] = exec.Command(os.Args[0], "-test.run=^TestClaimProcessHelper$", "-test.count=1")
		commands[i].Env = append(os.Environ(),
			"PODSCRIBE_CLAIM_HELPER=1",
			"PODSCRIBE_CLAIM_HOME="+home,
			"PODSCRIBE_CLAIM_READY="+readyPaths[i],
			"PODSCRIBE_CLAIM_START="+startPath,
		)
		commands[i].Stdout = &outputs[i]
		commands[i].Stderr = &outputs[i]
		if err := commands[i].Start(); err != nil {
			t.Fatalf("start claim process %d: %v", i, err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for _, readyPath := range readyPaths {
		for {
			if _, err := os.Stat(readyPath); err == nil {
				break
			} else if !os.IsNotExist(err) {
				t.Fatalf("stat claim readiness: %v", err)
			}
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for claim processes")
			}
			time.Sleep(time.Millisecond)
		}
	}
	if err := os.WriteFile(startPath, nil, 0o600); err != nil {
		t.Fatalf("release claim processes: %v", err)
	}
	winners := 0
	for i, command := range commands {
		if err := command.Wait(); err != nil {
			t.Errorf("claim process %d: %v\n%s", i, err, outputs[i].String())
		}
		if bytes.Contains(outputs[i].Bytes(), []byte("PODSCRIBE_CLAIM_WINNER")) {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("cross-process Claim() winners = %d, want 1", winners)
	}
}

func TestClaimProcessHelper(t *testing.T) {
	if os.Getenv("PODSCRIBE_CLAIM_HELPER") == "" {
		return
	}
	home := os.Getenv("PODSCRIBE_CLAIM_HOME")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.WriteFile(os.Getenv("PODSCRIBE_CLAIM_READY"), nil, 0o600); err != nil {
		t.Fatalf("signal claim readiness: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(os.Getenv("PODSCRIBE_CLAIM_START")); err == nil {
			break
		} else if !os.IsNotExist(err) {
			t.Fatalf("wait for claim release: %v", err)
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for claim release")
		}
		time.Sleep(time.Millisecond)
	}
	_, claimed, err := Claim(Record{JobKey: "cross-process-job", Status: StatusPending})
	if err != nil {
		t.Fatal(err)
	}
	if claimed {
		fmt.Println("PODSCRIBE_CLAIM_WINNER")
	}
}

func TestUpdateIfAttemptDoesNotOverwriteNewerAttempt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if _, err := Save(Record{JobKey: "attempt-transition", Status: StatusCompleted, AttemptID: "new-attempt"}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	_, saved, err := UpdateIfAttempt("attempt-transition", "old-attempt", func(record *Record) bool {
		record.Status = StatusSubmitted
		return true
	})
	if err != nil {
		t.Fatalf("UpdateIfAttempt() error = %v", err)
	}
	if saved {
		t.Fatal("UpdateIfAttempt() saved = true, want false")
	}
	record, found, err := Load("attempt-transition")
	if err != nil || !found || record.Status != StatusCompleted || record.AttemptID != "new-attempt" {
		t.Fatalf("Load() = %+v, %t, %v; want completed", record, found, err)
	}
}

func TestUpdateIfAttemptMutatesLatestRecord(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if _, err := Save(Record{JobKey: "attempt-merge", Status: StatusPending, AttemptID: "attempt"}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if _, saved, err := UpdateIfAttempt("attempt-merge", "attempt", func(record *Record) bool {
		record.WebhookRequestID = "request-id"
		return true
	}); err != nil || !saved {
		t.Fatalf("UpdateIfAttempt(request) = %t, %v", saved, err)
	}
	if _, saved, err := UpdateIfAttempt("attempt-merge", "attempt", func(record *Record) bool {
		record.Status = StatusCompleted
		record.RawResponse = []byte(`{"text":"completed"}`)
		return true
	}); err != nil || !saved {
		t.Fatalf("UpdateIfAttempt(completed) = %t, %v", saved, err)
	}
	record, found, err := Load("attempt-merge")
	if err != nil || !found || record.Status != StatusCompleted || record.WebhookRequestID != "request-id" {
		t.Fatalf("Load() = %+v, %t, %v; want merged completion", record, found, err)
	}
}

func TestSaveIfUnchangedRejectsStaleRecord(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if _, err := Save(Record{JobKey: "stale-transition", Status: StatusCompleted}); err != nil {
		t.Fatalf("Save(initial) error = %v", err)
	}
	stale, found, err := Load("stale-transition")
	if err != nil || !found {
		t.Fatalf("Load(initial) = %+v, %t, %v", stale, found, err)
	}
	current := stale
	current.RawResponse = []byte(`{"text":"newer"}`)
	if _, err := Save(current); err != nil {
		t.Fatalf("Save(newer) error = %v", err)
	}
	stale.RawResponse = []byte(`{"text":"stale"}`)
	_, saved, err := SaveIfUnchanged(stale, stale.UpdatedAt)
	if err != nil {
		t.Fatalf("SaveIfUnchanged() error = %v", err)
	}
	if saved {
		t.Fatal("SaveIfUnchanged() saved = true, want false")
	}
	record, found, err := Load("stale-transition")
	if err != nil || !found || !bytes.Equal(record.RawResponse, current.RawResponse) {
		t.Fatalf("Load() = %+v, %t, %v; want newer record", record, found, err)
	}
}

func TestFindCompletedByPathMatchesStoredPaths(t *testing.T) {
	setJobstoreTestHome(t)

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

func TestFindCompletedByPathIgnoresUnrelatedMalformedRecordFields(t *testing.T) {
	setJobstoreTestHome(t)
	path, err := Path("malformed-unrelated")
	if err != nil {
		t.Fatalf("Path() error = %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(path, []byte(`{
  "job_key": "malformed-unrelated",
  "status": "completed",
  "source_path": "other.mp3",
  "created_at": "not-a-timestamp"
}`), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	matches, err := FindCompletedByPath("episode.mp3")
	if err != nil {
		t.Fatalf("FindCompletedByPath() error = %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("FindCompletedByPath() = %+v, want no matches", matches)
	}
	if _, err := List(); err == nil {
		t.Fatal("List() error = nil, want malformed full record error")
	}
}

func TestFindCompletedByPathMatchesRelativeAndAbsolutePaths(t *testing.T) {
	setJobstoreTestHome(t)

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

func setJobstoreTestHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}
