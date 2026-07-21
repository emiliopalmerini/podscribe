package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/emiliopalmerini/elevenlabs-go/elevenlabs"
	"github.com/emiliopalmerini/podscribe/internal/audiomerge"
	"github.com/emiliopalmerini/podscribe/internal/jobstore"
)

func TestDoctorJSONWithoutAuth(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{"--json", "doctor"}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstderr=%s", err, stderr.String())
	}

	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			AuthAvailable bool   `json:"auth_available"`
			AuthSource    string `json:"auth_source"`
			RemoteCheck   string `json:"remote_check"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if !env.OK || env.Data.AuthAvailable || env.Data.AuthSource != "missing" || env.Data.RemoteCheck != "skipped_missing_auth" {
		t.Fatalf("doctor JSON = %+v", env)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
}

func TestVersionFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--version"},
		{"-v"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := Execute(context.Background(), args, strings.NewReader(""), &stdout, &stderr, "test")
			if err != nil {
				t.Fatalf("Execute() error = %v\nstderr=%s", err, stderr.String())
			}
			if got, want := stdout.String(), "podscribe test\n"; got != want {
				t.Fatalf("stdout = %q, want %q", got, want)
			}
			if stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty", stderr.String())
			}
		})
	}
}

func TestVersionFlagHonorsJSON(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{"--json", "--version"}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstderr=%s", err, stderr.String())
	}
	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			Version string `json:"version"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if !env.OK || env.Data.Version != "test" {
		t.Fatalf("version JSON = %+v", env)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
}

func TestHelpIncludesVersionFlags(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{"--help"}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstderr=%s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "-v, --version") {
		t.Fatalf("stdout = %q, want version flags", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
}

func TestDefaultTranscriptPath(t *testing.T) {
	got := defaultTranscriptPath("/tmp/audio/episode.final.mp3")
	want := "/tmp/audio/episode.final.transcript.md"
	if got != want {
		t.Fatalf("defaultTranscriptPath() = %q, want %q", got, want)
	}
}

func TestCollectKeyterms(t *testing.T) {
	path := filepath.Join(t.TempDir(), "terms.txt")
	if err := os.WriteFile(path, []byte("# names\nEmilio Palmerini\n\nPodscribe\n"), 0o644); err != nil {
		t.Fatalf("write terms: %v", err)
	}
	got, err := collectKeyterms([]string{" ElevenLabs "}, path)
	if err != nil {
		t.Fatalf("collectKeyterms() error = %v", err)
	}
	want := []string{"ElevenLabs", "Emilio Palmerini", "Podscribe"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("collectKeyterms() = %#v, want %#v", got, want)
	}
}

func TestValidateKeytermsRejectsUnsupportedCharacters(t *testing.T) {
	if err := validateKeyterms([]string{"bad <term>"}); err == nil {
		t.Fatal("validateKeyterms() error = nil, want unsupported character error")
	}
}

func TestEnsureWritableTargetRequiresForce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "episode.transcript.md")
	if err := os.WriteFile(path, []byte("edited"), 0o644); err != nil {
		t.Fatalf("write existing: %v", err)
	}
	if err := ensureWritableTarget(path, false); err == nil {
		t.Fatal("ensureWritableTarget() error = nil, want overwrite protection")
	}
	if err := ensureWritableTarget(path, true); err != nil {
		t.Fatalf("ensureWritableTarget(force) error = %v", err)
	}
}

func TestTranscribeReportsUploadProgress(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")

	audio := filepath.Join(t.TempDir(), "episode.mp3")
	if err := os.WriteFile(audio, []byte(strings.Repeat("audio", 4096)), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	server := newTranscribeTestServer(t)
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", audio,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}

	stderrText := stderr.String()
	if !strings.Contains(stderrText, "Uploading "+audio) {
		t.Fatalf("stderr = %q, want upload start", stderrText)
	}
	if !strings.Contains(stderrText, "Uploaded ") {
		t.Fatalf("stderr = %q, want upload progress", stderrText)
	}
	if !strings.Contains(stderrText, "Upload complete; waiting for ElevenLabs to transcribe") {
		t.Fatalf("stderr = %q, want upload completion", stderrText)
	}
	if !strings.Contains(stdout.String(), "Wrote "+defaultTranscriptPath(audio)) {
		t.Fatalf("stdout = %q, want output path", stdout.String())
	}
}

func TestTranscribeJSONSuppressesUploadProgress(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")

	audio := filepath.Join(t.TempDir(), "episode.mp3")
	if err := os.WriteFile(audio, []byte("fake audio"), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	server := newTranscribeTestServer(t)
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--json",
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", audio,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			OutputPath string `json:"output_path"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if !env.OK || env.Data.OutputPath != defaultTranscriptPath(audio) {
		t.Fatalf("transcribe JSON = %+v", env)
	}
}

func TestTranscribeQuotaErrorIsActionable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")

	dir := t.TempDir()
	audio := filepath.Join(dir, "episode.mp3")
	if err := os.WriteFile(audio, []byte(strings.Repeat("audio", 4096)), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	outPath := defaultTranscriptPath(audio)
	server := newTranscribeQuotaTestServer(t)
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", audio,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err == nil {
		t.Fatal("Execute() error = nil, want quota error")
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}
	stderrText := stderr.String()
	for _, want := range []string{
		"Upload complete; waiting for ElevenLabs to transcribe",
		"Error: ElevenLabs quota exceeded",
		"315 credits remaining",
		"request_id: req_quota",
	} {
		if !strings.Contains(stderrText, want) {
			t.Fatalf("stderr = %q, want substring %q", stderrText, want)
		}
	}
	if _, err := os.Stat(outPath); !os.IsNotExist(err) {
		t.Fatalf("transcript output exists or stat failed unexpectedly: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	err = Execute(context.Background(), []string{
		"--json",
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", audio,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err == nil {
		t.Fatal("Execute(--json) error = nil, want quota error")
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
	var env struct {
		OK    bool `json:"ok"`
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if env.OK || env.Error.Code != "quota_error" {
		t.Fatalf("quota JSON = %+v", env)
	}
	if !strings.Contains(env.Error.Message, "ElevenLabs quota exceeded") || !strings.Contains(env.Error.Message, "315 credits remaining") {
		t.Fatalf("quota JSON message = %q", env.Error.Message)
	}
	if _, err := os.Stat(outPath); !os.IsNotExist(err) {
		t.Fatalf("transcript output exists or stat failed unexpectedly: %v", err)
	}
}

func TestTranscribeTimestampFlagControlsMarkdownTimestamps(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")

	dir := t.TempDir()
	audio := filepath.Join(dir, "episode.mp3")
	if err := os.WriteFile(audio, []byte("fake audio"), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	server := newTranscribeTestServer(t)
	defer server.Close()

	noTimestamps := filepath.Join(dir, "no-timestamps.md")
	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", audio,
		"--out", noTimestamps,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() without --timestamps error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	md, err := os.ReadFile(noTimestamps)
	if err != nil {
		t.Fatalf("read transcript without timestamps: %v", err)
	}
	if strings.Contains(string(md), "[00:00:01]") {
		t.Fatalf("transcript included timestamps by default:\n%s", string(md))
	}
	if !strings.Contains(string(md), "Hello world.") {
		t.Fatalf("transcript missing text:\n%s", string(md))
	}

	withTimestamps := filepath.Join(dir, "with-timestamps.md")
	stdout.Reset()
	stderr.Reset()
	err = Execute(context.Background(), []string{
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", audio,
		"--out", withTimestamps,
		"--timestamps",
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() with --timestamps error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	md, err = os.ReadFile(withTimestamps)
	if err != nil {
		t.Fatalf("read transcript with timestamps: %v", err)
	}
	if !strings.Contains(string(md), "[00:00:01] Hello world.") {
		t.Fatalf("transcript missing timestamped text:\n%s", string(md))
	}
}

func TestTranscribeSpeakerNamesImplyDiarizationAndRenderNames(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")

	dir := t.TempDir()
	audio := filepath.Join(dir, "episode.mp3")
	if err := os.WriteFile(audio, []byte("fake audio"), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	outPath := filepath.Join(dir, "named.md")
	var fields map[string][]string
	server := newTranscribeFieldsTestServer(t, &fields, `{"language_code":"en","text":"Hello. Thanks!","words":[{"text":"Hello.","start":1.2,"end":1.4,"type":"word","speaker_id":"speaker_0"},{"text":"Thanks!","start":2.5,"end":2.8,"type":"word","speaker_id":"speaker_1"}],"transcription_id":"tx_123"}`)
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", audio,
		"--out", outPath,
		"--speaker-name", "Emilio Palmerini",
		"--speaker-name", "Guest",
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}

	md, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	for _, want := range []string{
		"Emilio Palmerini: Hello.",
		"Guest: Thanks!",
	} {
		if !strings.Contains(string(md), want) {
			t.Fatalf("transcript missing %q:\n%s", want, string(md))
		}
	}
	if got := strings.Join(fields["diarize"], "|"); got != "true" {
		t.Fatalf("diarize fields = %q, want true", got)
	}
	if got := strings.Join(fields["num_speakers"], "|"); got != "2" {
		t.Fatalf("num_speakers fields = %q, want 2", got)
	}
}

func TestTranscribeSpeakerNamesFileAndFlagsAppendInOrder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")

	dir := t.TempDir()
	audio := filepath.Join(dir, "episode.mp3")
	if err := os.WriteFile(audio, []byte("fake audio"), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	namesPath := filepath.Join(dir, "speakers.txt")
	if err := os.WriteFile(namesPath, []byte("# regular speakers\nEmilio\n\nGuest\n"), 0o644); err != nil {
		t.Fatalf("write speaker names: %v", err)
	}
	outPath := filepath.Join(dir, "named.md")
	var fields map[string][]string
	server := newTranscribeFieldsTestServer(t, &fields, `{"language_code":"en","text":"One. Two. Three.","words":[{"text":"One.","start":1.2,"end":1.4,"type":"word","speaker_id":"speaker_0"},{"text":"Two.","start":2.5,"end":2.8,"type":"word","speaker_id":"speaker_1"},{"text":"Three.","start":3.5,"end":3.8,"type":"word","speaker_id":"speaker_2"}],"transcription_id":"tx_123"}`)
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", audio,
		"--out", outPath,
		"--speaker-names-file", namesPath,
		"--speaker-name", "Producer",
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}

	md, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	for _, want := range []string{
		"Emilio: One.",
		"Guest: Two.",
		"Producer: Three.",
	} {
		if !strings.Contains(string(md), want) {
			t.Fatalf("transcript missing %q:\n%s", want, string(md))
		}
	}
	if got := strings.Join(fields["num_speakers"], "|"); got != "3" {
		t.Fatalf("num_speakers fields = %q, want 3", got)
	}
}

func TestTranscribeVideoExtractsAudioBeforeUpload(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")

	dir := t.TempDir()
	argsPath := filepath.Join(dir, "ffmpeg-args.txt")
	installFakeVideoAudioExtractor(t, dir, argsPath, "extracted audio")
	video := filepath.Join(dir, "episode.mp4")
	if err := os.WriteFile(video, []byte("video bytes"), 0o644); err != nil {
		t.Fatalf("write video: %v", err)
	}

	var uploaded string
	var uploadedFilename string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/user" {
			_, _ = w.Write([]byte(`{"user_id":"user_test","seat_type":"workspace_admin","created_at":1}`))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/speech-to-text" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatalf("MultipartReader() error = %v", err)
		}
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("NextPart() error = %v", err)
			}
			b, err := io.ReadAll(part)
			if err != nil {
				t.Fatalf("read multipart part: %v", err)
			}
			if part.FormName() == "file" {
				uploaded = string(b)
				uploadedFilename = part.FileName()
			}
		}
		_, _ = w.Write([]byte(`{"language_code":"en","text":"Hello video.","words":[{"text":"Hello","start":1.2,"end":1.4,"type":"word"},{"text":"video.","start":1.5,"end":1.8,"type":"word"}],"transcription_id":"tx_video"}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--json",
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", video,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
	if uploaded != "extracted audio" {
		t.Fatalf("uploaded file content = %q, want extracted audio", uploaded)
	}
	if filepath.Ext(uploadedFilename) != ".m4a" {
		t.Fatalf("uploaded filename = %q, want .m4a", uploadedFilename)
	}

	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			OutputPath string `json:"output_path"`
			SourceFile string `json:"source_file"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if !env.OK || env.Data.SourceFile != video || env.Data.OutputPath != defaultTranscriptPath(video) {
		t.Fatalf("video transcribe JSON = %+v", env)
	}
	md, err := os.ReadFile(defaultTranscriptPath(video))
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	if !strings.Contains(string(md), `source_file: "episode.mp4"`) || !strings.Contains(string(md), "Hello video.") {
		t.Fatalf("video transcript missing source or text:\n%s", string(md))
	}

	argsBytes, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatalf("read ffmpeg args: %v", err)
	}
	args := string(argsBytes)
	for _, want := range []string{
		"-i\n" + video,
		"-map\n0:a:0",
		"-c:a\ncopy",
	} {
		if !strings.Contains(args, want) {
			t.Fatalf("ffmpeg args missing %q\n%s", want, args)
		}
	}

	entries, err := jobstore.List()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(entries) != 1 || entries[0].Record.SourcePath != video {
		t.Fatalf("job entries = %+v, want original video source path", entries)
	}
}

func TestTranscribeVideoCacheHitSkipsExtraction(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")

	dir := t.TempDir()
	argsPath := filepath.Join(dir, "ffmpeg-args.txt")
	installFakeVideoAudioExtractor(t, dir, argsPath, "extracted audio")
	video := filepath.Join(dir, "episode.mov")
	if err := os.WriteFile(video, []byte("video bytes"), 0o644); err != nil {
		t.Fatalf("write video: %v", err)
	}
	server, postCount := newCacheTestServer(t)
	defer server.Close()

	firstOut := filepath.Join(dir, "first.md")
	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--json",
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", video,
		"--out", firstOut,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("first Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}

	t.Setenv("PATH", t.TempDir())
	secondOut := filepath.Join(dir, "second.md")
	stdout.Reset()
	stderr.Reset()
	err = Execute(context.Background(), []string{
		"--json",
		"--api-key", "rotated-test-key",
		"--base-url", server.URL,
		"transcribe", video,
		"--out", secondOut,
		"--timestamps",
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("second Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	if *postCount != 1 {
		t.Fatalf("transcribe POST count = %d, want 1", *postCount)
	}
	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			CacheStatus string `json:"cache_status"`
			ReusedCache bool   `json:"reused_cache"`
			SourceFile  string `json:"source_file"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if !env.OK || env.Data.CacheStatus != "hit" || !env.Data.ReusedCache || env.Data.SourceFile != video {
		t.Fatalf("cache JSON = %+v", env)
	}
	if _, err := os.Stat(secondOut); err != nil {
		t.Fatalf("cached transcript was not written: %v", err)
	}
}

func TestTranscribeTracksMergesAndUploadsMultichannelAudio(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")

	dir := t.TempDir()
	argsPath := filepath.Join(dir, "ffmpeg-args.txt")
	installFakeMergeTools(t, dir, argsPath)
	emilio := filepath.Join(dir, "emilio.wav")
	guest := filepath.Join(dir, "guest.wav")
	for _, path := range []string{emilio, guest} {
		if err := os.WriteFile(path, []byte("track audio"), 0o644); err != nil {
			t.Fatalf("write track: %v", err)
		}
	}

	var fields map[string][]string
	var uploaded string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/user" {
			_, _ = w.Write([]byte(`{"user_id":"user_test","seat_type":"workspace_admin","created_at":1}`))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/speech-to-text" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatalf("MultipartReader() error = %v", err)
		}
		fields = map[string][]string{}
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("NextPart() error = %v", err)
			}
			b, err := io.ReadAll(part)
			if err != nil {
				t.Fatalf("read multipart part: %v", err)
			}
			if part.FormName() == "file" {
				uploaded = string(b)
				continue
			}
			fields[part.FormName()] = append(fields[part.FormName()], string(b))
		}
		_, _ = w.Write([]byte(`{"language_code":"en","text":"Hello. Thanks!","words":[{"text":"Hello.","start":1.0,"end":1.2,"type":"word","channel_index":0},{"text":"Thanks!","start":1.5,"end":1.8,"type":"word","channel_index":1}],"transcription_id":"tx_123"}`))
	}))
	defer server.Close()

	outPath := filepath.Join(dir, "episode.md")
	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe",
		"--track", "Emilio=" + emilio,
		"--track", "Guest=" + guest,
		"--track-offset", "Guest=1.5s",
		"--out", outPath,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}

	if uploaded != "merged audio" {
		t.Fatalf("uploaded file content = %q, want merged audio", uploaded)
	}
	if got := strings.Join(fields["use_multi_channel"], "|"); got != "true" {
		t.Fatalf("use_multi_channel fields = %q, want true", got)
	}
	if got := strings.Join(fields["multichannel_output_style"], "|"); got != "combined" {
		t.Fatalf("multichannel_output_style fields = %q, want combined", got)
	}
	if got := strings.Join(fields["diarize"], "|"); got != "" {
		t.Fatalf("diarize fields = %q, want unset for multichannel tracks", got)
	}

	argsBytes, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatalf("read ffmpeg args: %v", err)
	}
	if !strings.Contains(string(argsBytes), "adelay=1500:all=1") {
		t.Fatalf("ffmpeg args missing offset delay:\n%s", string(argsBytes))
	}

	md, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	for _, want := range []string{
		"Emilio: Hello.",
		"Guest: Thanks!",
	} {
		if !strings.Contains(string(md), want) {
			t.Fatalf("transcript missing %q:\n%s", want, string(md))
		}
	}
	for _, want := range []string{
		"Channel 0: Emilio",
		"Channel 1: Guest",
		"offset 1.5s",
	} {
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("stderr missing %q:\n%s", want, stderr.String())
		}
	}

	entries, err := jobstore.List()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("job cache entries = %d, want 1", len(entries))
	}
	record := entries[0].Record
	if record.SourcePath != "" {
		t.Fatalf("multichannel SourcePath = %q, want empty because merged temp audio is not durable", record.SourcePath)
	}
	if len(record.InputTracks) != 2 || record.InputTracks[1].Name != "Guest" || record.InputTracks[1].OffsetNanos != int64(1500*time.Millisecond) {
		t.Fatalf("input tracks = %+v, want stored track metadata", record.InputTracks)
	}
}

func TestTranscribeTracksCanUploadMixedDownAudio(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")

	dir := t.TempDir()
	argsPath := filepath.Join(dir, "ffmpeg-args.txt")
	installFakeMergeTools(t, dir, argsPath)
	emilio := filepath.Join(dir, "emilio.wav")
	guest := filepath.Join(dir, "guest.wav")
	for _, path := range []string{emilio, guest} {
		if err := os.WriteFile(path, []byte("track audio"), 0o644); err != nil {
			t.Fatalf("write track: %v", err)
		}
	}

	var fields map[string][]string
	var uploaded string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/user" {
			_, _ = w.Write([]byte(`{"user_id":"user_test","seat_type":"workspace_admin","created_at":1}`))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/speech-to-text" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatalf("MultipartReader() error = %v", err)
		}
		fields = map[string][]string{}
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("NextPart() error = %v", err)
			}
			b, err := io.ReadAll(part)
			if err != nil {
				t.Fatalf("read multipart part: %v", err)
			}
			if part.FormName() == "file" {
				uploaded = string(b)
				continue
			}
			fields[part.FormName()] = append(fields[part.FormName()], string(b))
		}
		_, _ = w.Write([]byte(`{"language_code":"en","text":"Hello. Thanks!","words":[{"text":"Hello.","start":1.0,"end":1.2,"type":"word","speaker_id":"speaker_0"},{"text":"Thanks!","start":1.5,"end":1.8,"type":"word","speaker_id":"speaker_1"}],"transcription_id":"tx_123"}`))
	}))
	defer server.Close()

	outPath := filepath.Join(dir, "episode.md")
	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe",
		"--track", "Emilio=" + emilio,
		"--track", "Guest=" + guest,
		"--track-offset", "Guest=1.5s",
		"--track-mixdown",
		"--out", outPath,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}

	if uploaded != "merged audio" {
		t.Fatalf("uploaded file content = %q, want mixed audio", uploaded)
	}
	if got := strings.Join(fields["use_multi_channel"], "|"); got != "" {
		t.Fatalf("use_multi_channel fields = %q, want unset", got)
	}
	if got := strings.Join(fields["multichannel_output_style"], "|"); got != "" {
		t.Fatalf("multichannel_output_style fields = %q, want unset", got)
	}
	if got := strings.Join(fields["diarize"], "|"); got != "true" {
		t.Fatalf("diarize fields = %q, want true", got)
	}
	if got := strings.Join(fields["num_speakers"], "|"); got != "2" {
		t.Fatalf("num_speakers fields = %q, want 2", got)
	}

	argsBytes, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatalf("read ffmpeg args: %v", err)
	}
	args := string(argsBytes)
	if !strings.Contains(args, "amix=inputs=2:duration=longest") {
		t.Fatalf("ffmpeg args missing mixdown filter:\n%s", args)
	}
	if strings.Contains(args, "amerge=inputs=2") {
		t.Fatalf("ffmpeg args used multichannel merge:\n%s", args)
	}

	md, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	for _, want := range []string{
		"Emilio: Hello.",
		"Guest: Thanks!",
	} {
		if !strings.Contains(string(md), want) {
			t.Fatalf("transcript missing %q:\n%s", want, string(md))
		}
	}
	for _, want := range []string{
		"Track mixdown map:",
		"Track 2: Guest",
		"Mixed down 2 tracks",
	} {
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("stderr missing %q:\n%s", want, stderr.String())
		}
	}

	entries, err := jobstore.List()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("job cache entries = %d, want 1", len(entries))
	}
	record := entries[0].Record
	if record.RemoteRequest.UseMultiChannel {
		t.Fatalf("UseMultiChannel = true, want false")
	}
	if !record.RemoteRequest.Diarize || record.RemoteRequest.Speakers != 2 {
		t.Fatalf("remote request = %+v, want diarize with 2 speakers", record.RemoteRequest)
	}
	if len(record.InputTracks) != 2 || record.InputTracks[1].Name != "Guest" || record.InputTracks[1].OffsetNanos != int64(1500*time.Millisecond) {
		t.Fatalf("input tracks = %+v, want stored track metadata", record.InputTracks)
	}
}

func TestCollectTracksParsesOffsets(t *testing.T) {
	dir := t.TempDir()
	host := filepath.Join(dir, "host.wav")
	guest := filepath.Join(dir, "guest.wav")
	for _, path := range []string{host, guest} {
		if err := os.WriteFile(path, []byte("track audio"), 0o644); err != nil {
			t.Fatalf("write track: %v", err)
		}
	}

	tracks, err := collectTracks(
		[]string{"Host=" + host, "Guest=" + guest},
		[]string{"Guest=1.25", "Host=-500ms"},
		false,
	)
	if err != nil {
		t.Fatalf("collectTracks() error = %v", err)
	}
	if tracks[0].Offset.String() != "-500ms" || tracks[1].Offset.String() != "1.25s" {
		t.Fatalf("offsets = %s, %s; want -500ms and 1.25s", tracks[0].Offset, tracks[1].Offset)
	}

	if _, err := collectTracks([]string{"Host=" + host}, []string{"Guest=1s"}, false); err == nil {
		t.Fatal("collectTracks() error = nil, want unknown track offset error")
	}
}

func TestTranscribeReusesCompletedJobCache(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")

	dir := t.TempDir()
	audio := filepath.Join(dir, "episode.mp3")
	if err := os.WriteFile(audio, []byte("fake audio"), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	server, postCount := newCacheTestServer(t)
	defer server.Close()

	firstOut := filepath.Join(dir, "first.md")
	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--json",
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", audio,
		"--out", firstOut,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("first Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}

	secondOut := filepath.Join(dir, "second.md")
	stdout.Reset()
	stderr.Reset()
	err = Execute(context.Background(), []string{
		"--json",
		"--api-key", "rotated-test-key",
		"--base-url", server.URL,
		"transcribe", audio,
		"--out", secondOut,
		"--timestamps",
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("second Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	if *postCount != 1 {
		t.Fatalf("transcribe POST count = %d, want 1", *postCount)
	}
	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			CacheStatus string `json:"cache_status"`
			ReusedCache bool   `json:"reused_cache"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if !env.OK || env.Data.CacheStatus != "hit" || !env.Data.ReusedCache {
		t.Fatalf("cache JSON = %+v", env)
	}
	md, err := os.ReadFile(secondOut)
	if err != nil {
		t.Fatalf("read cached transcript: %v", err)
	}
	if !strings.Contains(string(md), "[00:00:01] Hello world.") {
		t.Fatalf("cached transcript was not re-rendered with current timestamp flag:\n%s", string(md))
	}
}

func TestTranscribeWritesSubtitlesAndReusesCache(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")

	dir := t.TempDir()
	audio := filepath.Join(dir, "episode.mp3")
	if err := os.WriteFile(audio, []byte("fake audio"), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	server, postCount := newCacheTestServer(t)
	defer server.Close()

	firstOut := filepath.Join(dir, "first.md")
	firstSRT := filepath.Join(dir, "first.srt")
	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--json",
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", audio,
		"--out", firstOut,
		"--subtitles",
		"--subtitle-format", "srt",
		"--subtitle-out", firstSRT,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("first Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	srt, err := os.ReadFile(firstSRT)
	if err != nil {
		t.Fatalf("read first subtitle: %v", err)
	}
	if !strings.Contains(string(srt), "00:00:01,200 --> 00:00:01,800") || !strings.Contains(string(srt), "Hello world.") {
		t.Fatalf("SRT subtitle missing cue:\n%s", string(srt))
	}

	var first struct {
		OK   bool `json:"ok"`
		Data struct {
			SubtitleOutputs []struct {
				Format     string `json:"format"`
				OutputPath string `json:"output_path"`
				CueCount   int    `json:"cue_count"`
			} `json:"subtitle_outputs"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &first); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if !first.OK || len(first.Data.SubtitleOutputs) != 1 || first.Data.SubtitleOutputs[0].Format != "srt" || first.Data.SubtitleOutputs[0].OutputPath != firstSRT || first.Data.SubtitleOutputs[0].CueCount != 1 {
		t.Fatalf("subtitle JSON = %+v", first)
	}

	secondOut := filepath.Join(dir, "second.md")
	secondVTT := filepath.Join(dir, "second.vtt")
	stdout.Reset()
	stderr.Reset()
	err = Execute(context.Background(), []string{
		"--json",
		"--api-key", "rotated-test-key",
		"--base-url", server.URL,
		"transcribe", audio,
		"--out", secondOut,
		"--subtitle-format", "vtt",
		"--subtitle-out", secondVTT,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("second Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	if *postCount != 1 {
		t.Fatalf("transcribe POST count = %d, want 1", *postCount)
	}
	vtt, err := os.ReadFile(secondVTT)
	if err != nil {
		t.Fatalf("read second subtitle: %v", err)
	}
	if !strings.HasPrefix(string(vtt), "WEBVTT\n\n") || !strings.Contains(string(vtt), "00:00:01.200 --> 00:00:01.800") {
		t.Fatalf("VTT subtitle missing cue:\n%s", string(vtt))
	}
	var second struct {
		OK   bool `json:"ok"`
		Data struct {
			CacheStatus string `json:"cache_status"`
			ReusedCache bool   `json:"reused_cache"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &second); err != nil {
		t.Fatalf("second stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if !second.OK || second.Data.CacheStatus != "hit" || !second.Data.ReusedCache {
		t.Fatalf("cache JSON = %+v", second)
	}
}

func TestTranscribeSubmittedJobBlocksAutomaticRetry(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")

	dir := t.TempDir()
	audio := filepath.Join(dir, "episode.mp3")
	if err := os.WriteFile(audio, []byte("fake audio"), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	server, postCount := newCacheTestServer(t)
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", audio,
		"--webhook",
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("webhook Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	err = Execute(context.Background(), []string{
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", audio,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err == nil {
		t.Fatal("Execute() error = nil, want submitted job retry block")
	}
	if *postCount != 1 {
		t.Fatalf("transcribe POST count = %d, want 1", *postCount)
	}
	if !strings.Contains(stderr.String(), "is submitted") || !strings.Contains(stderr.String(), "--force") {
		t.Fatalf("stderr = %q, want submitted retry guidance", stderr.String())
	}
}

func TestImportWebhookCompletesJobCache(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")

	dir := t.TempDir()
	audio := filepath.Join(dir, "episode.mp3")
	if err := os.WriteFile(audio, []byte("fake audio"), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	server, postCount := newCacheTestServer(t)
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--json",
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", audio,
		"--webhook",
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("webhook Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	var submitted struct {
		Data struct {
			JobKey string `json:"job_key"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &submitted); err != nil {
		t.Fatalf("webhook stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if submitted.Data.JobKey == "" {
		t.Fatalf("missing job key in webhook output: %s", stdout.String())
	}

	importOut := filepath.Join(dir, "imported.md")
	importRaw := filepath.Join(dir, "imported.json")
	payload := `{
		"webhook_metadata": {"podscribe_job_key": "` + submitted.Data.JobKey + `"},
		"data": {
			"language_code": "en",
			"text": "Hello world.",
			"words": [
				{"text":"Hello","start":1.2,"end":1.4,"type":"word"},
				{"text":"world.","start":1.5,"end":1.8,"type":"word"}
			],
			"transcription_id": "tx_webhook"
		}
	}`
	stdout.Reset()
	stderr.Reset()
	err = Execute(context.Background(), []string{
		"--json",
		"transcripts", "import-webhook", "-",
		"--out", importOut,
		"--raw-out", importRaw,
	}, strings.NewReader(payload), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("import webhook Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	md, err := os.ReadFile(importOut)
	if err != nil {
		t.Fatalf("read imported markdown: %v", err)
	}
	if !strings.Contains(string(md), "Hello world.") {
		t.Fatalf("imported markdown missing transcript:\n%s", string(md))
	}
	if _, err := os.Stat(importRaw); err != nil {
		t.Fatalf("raw import was not written: %v", err)
	}

	rerunOut := filepath.Join(dir, "rerun.md")
	stdout.Reset()
	stderr.Reset()
	err = Execute(context.Background(), []string{
		"--json",
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", audio,
		"--out", rerunOut,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("rerun Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	if *postCount != 1 {
		t.Fatalf("transcribe POST count = %d, want only webhook submit POST", *postCount)
	}
}

func TestTranscriptSubtitlesWritesSRTAndVTTFromCache(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	audio := filepath.Join(dir, "episode.mp3")
	outPath := filepath.Join(dir, "episode.transcript.md")
	start0, end0 := 1.2, 1.4
	start1, end1 := 1.5, 1.8
	start2, end2 := 2.5, 2.8
	raw, err := json.Marshal(map[string]any{
		"language_code":    "en",
		"text":             "Hello world. Thanks!",
		"transcription_id": "tx_subtitles",
		"words": []map[string]any{
			{"text": "Hello", "start": start0, "end": end0, "type": "word", "speaker_id": "speaker_0"},
			{"text": "world.", "start": start1, "end": end1, "type": "word", "speaker_id": "speaker_0"},
			{"text": "Thanks!", "start": start2, "end": end2, "type": "word", "speaker_id": "speaker_1"},
		},
	})
	if err != nil {
		t.Fatalf("marshal raw transcript: %v", err)
	}
	saveLocateRecord(t, jobstore.Record{
		JobKey:     "subtitle-cache",
		Status:     jobstore.StatusCompleted,
		SourcePath: audio,
		OutputPath: outPath,
		RenderRequest: jobstore.RenderRequest{
			SpeakerNames: []string{"Emilio", "Guest"},
		},
		RawResponse: raw,
	})

	subtitleDir := t.TempDir()
	var stdout, stderr bytes.Buffer
	err = Execute(context.Background(), []string{
		"--json",
		"transcripts", "subtitles", audio,
		"--format", "both",
		"--out-dir", subtitleDir,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}

	srtPath := filepath.Join(subtitleDir, "episode.srt")
	vttPath := filepath.Join(subtitleDir, "episode.vtt")
	srt, err := os.ReadFile(srtPath)
	if err != nil {
		t.Fatalf("read SRT: %v", err)
	}
	if !strings.Contains(string(srt), "Emilio: Hello world.") || !strings.Contains(string(srt), "Guest: Thanks!") {
		t.Fatalf("SRT missing speaker labels:\n%s", string(srt))
	}
	vtt, err := os.ReadFile(vttPath)
	if err != nil {
		t.Fatalf("read VTT: %v", err)
	}
	if !strings.HasPrefix(string(vtt), "WEBVTT\n\n") || !strings.Contains(string(vtt), "Emilio: Hello world.") {
		t.Fatalf("VTT missing expected content:\n%s", string(vtt))
	}

	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			JobKey          string `json:"job_key"`
			SubtitleOutputs []struct {
				Format        string   `json:"format"`
				OutputPath    string   `json:"output_path"`
				CueCount      int      `json:"cue_count"`
				SpeakerLabels []string `json:"speaker_labels"`
			} `json:"subtitle_outputs"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if !env.OK || env.Data.JobKey != "subtitle-cache" || len(env.Data.SubtitleOutputs) != 2 {
		t.Fatalf("subtitle JSON = %+v", env)
	}
	if env.Data.SubtitleOutputs[0].Format != "srt" || env.Data.SubtitleOutputs[0].OutputPath != srtPath || env.Data.SubtitleOutputs[0].CueCount != 2 {
		t.Fatalf("first subtitle output = %+v", env.Data.SubtitleOutputs[0])
	}
	if strings.Join(env.Data.SubtitleOutputs[0].SpeakerLabels, "|") != "Emilio|Guest" {
		t.Fatalf("speaker labels = %#v", env.Data.SubtitleOutputs[0].SpeakerLabels)
	}
}

func TestTranscriptLocateFindsSelectedTextFromCache(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	audio := filepath.Join(dir, "episode.mp3")
	outPath := filepath.Join(dir, "episode.transcript.md")
	saveLocateRecord(t, jobstore.Record{
		JobKey:     "locate-json",
		Status:     jobstore.StatusCompleted,
		SourcePath: audio,
		OutputPath: outPath,
		RawResponse: json.RawMessage(`{
			"language_code":"en",
			"text":"Before Hello world after.",
			"words":[
				{"text":"Before","start":1.0,"end":1.1,"type":"word"},
				{"text":"Hello","start":1.2,"end":1.4,"type":"word"},
				{"text":"world.","start":1.5,"end":1.8,"type":"word"},
				{"text":"after.","start":2.0,"end":2.2,"type":"word"}
			],
			"transcription_id":"tx_locate"
		}`),
	})

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--json",
		"transcripts", "locate", outPath,
		"--text", "[00:00:01] Speaker 1: hello world",
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}

	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			JobKey     string `json:"job_key"`
			SourcePath string `json:"source_path"`
			Matches    []struct {
				StartSeconds float64 `json:"start_seconds"`
				EndSeconds   float64 `json:"end_seconds"`
				Timestamp    string  `json:"timestamp"`
				Text         string  `json:"text"`
				Context      string  `json:"context"`
			} `json:"matches"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if !env.OK || env.Data.JobKey != "locate-json" || env.Data.SourcePath != audio {
		t.Fatalf("locate JSON = %+v", env)
	}
	if len(env.Data.Matches) != 1 {
		t.Fatalf("matches = %+v, want 1", env.Data.Matches)
	}
	match := env.Data.Matches[0]
	if match.Timestamp != "00:00:01.200" || match.StartSeconds != 1.2 || match.EndSeconds != 1.8 {
		t.Fatalf("match timing = %+v, want 1.2-1.8", match)
	}
	if match.Text != "Hello world." || !strings.Contains(match.Context, "Before Hello world. after.") {
		t.Fatalf("match text/context = %+v", match)
	}
}

func TestTranscriptLocateReadsSelectedTextFromStdin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	audio := filepath.Join(dir, "episode.mp3")
	saveLocateRecord(t, jobstore.Record{
		JobKey:     "locate-stdin",
		Status:     jobstore.StatusCompleted,
		SourcePath: audio,
		RawResponse: json.RawMessage(`{
			"language_code":"en",
			"text":"Hello world.",
			"words":[
				{"text":"Hello","start":1.2,"end":1.4,"type":"word"},
				{"text":"world.","start":1.5,"end":1.8,"type":"word"}
			],
			"transcription_id":"tx_locate"
		}`),
	})

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"transcripts", "locate", audio,
		"--text", "-",
	}, strings.NewReader("Speaker 1: Hello world"), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	for _, want := range []string{
		"Timestamp: 00:00:01.200 (1.200s)",
		"Audio: " + audio,
		"Match: Hello world.",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("stdout = %q, want %q", stdout.String(), want)
		}
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
}

func TestTranscriptLocateRequiresJobKeyForAmbiguousCacheMatch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	sharedOut := filepath.Join(dir, "episode.transcript.md")
	saveLocateRecord(t, jobstore.Record{
		JobKey:     "locate-a",
		Status:     jobstore.StatusCompleted,
		OutputPath: sharedOut,
		RawResponse: json.RawMessage(`{
			"language_code":"en",
			"text":"First phrase.",
			"words":[{"text":"First","start":1.0,"end":1.1,"type":"word"}],
			"transcription_id":"tx_a"
		}`),
	})
	saveLocateRecord(t, jobstore.Record{
		JobKey:     "locate-b",
		Status:     jobstore.StatusCompleted,
		OutputPath: sharedOut,
		RawResponse: json.RawMessage(`{
			"language_code":"en",
			"text":"Second phrase.",
			"words":[{"text":"Second","start":2.0,"end":2.1,"type":"word"}],
			"transcription_id":"tx_b"
		}`),
	})

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"transcripts", "locate", sharedOut,
		"--text", "Second",
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err == nil {
		t.Fatal("Execute() error = nil, want ambiguous cache error")
	}
	if !strings.Contains(stderr.String(), "matches multiple completed jobs (locate-a, locate-b)") {
		t.Fatalf("stderr = %q, want ambiguous cache guidance", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	err = Execute(context.Background(), []string{
		"transcripts", "locate", sharedOut,
		"--job-key", "locate-b",
		"--text", "Second",
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute(--job-key) error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Timestamp: 00:00:02.000 (2.000s)") {
		t.Fatalf("stdout = %q, want locate-b timestamp", stdout.String())
	}
}

func TestTranscriptLocateWritesClipOut(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	installFakeFFmpegForCLITest(t, dir)
	audio := filepath.Join(dir, "episode.mp3")
	clipOut := filepath.Join(dir, "clip.mp3")
	if err := os.WriteFile(audio, []byte("fake audio"), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	saveLocateRecord(t, jobstore.Record{
		JobKey:     "locate-clip",
		Status:     jobstore.StatusCompleted,
		SourcePath: audio,
		RawResponse: json.RawMessage(`{
			"language_code":"en",
			"text":"Hello world.",
			"words":[
				{"text":"Hello","start":1.2,"end":1.4,"type":"word"},
				{"text":"world.","start":1.5,"end":1.8,"type":"word"}
			],
			"transcription_id":"tx_locate"
		}`),
	})

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--json",
		"transcripts", "locate", audio,
		"--text", "Hello world",
		"--clip-out", clipOut,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
	if b, err := os.ReadFile(clipOut); err != nil || string(b) != "clip" {
		t.Fatalf("clip content = %q, err=%v", string(b), err)
	}

	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			Clip *struct {
				SourcePath      string  `json:"source_path"`
				OutputPath      string  `json:"output_path"`
				StartSeconds    float64 `json:"start_seconds"`
				EndSeconds      float64 `json:"end_seconds"`
				DurationSeconds float64 `json:"duration_seconds"`
				MediaType       string  `json:"media_type"`
				StreamCopy      bool    `json:"stream_copy"`
				Transcoded      bool    `json:"transcoded"`
			} `json:"clip"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if !env.OK || env.Data.Clip == nil {
		t.Fatalf("locate JSON = %+v, want clip metadata", env)
	}
	if env.Data.Clip.SourcePath != audio || env.Data.Clip.OutputPath != clipOut {
		t.Fatalf("clip paths = %+v, want source/output paths", env.Data.Clip)
	}
	if env.Data.Clip.StartSeconds != 1.2 || env.Data.Clip.EndSeconds != 1.8 || env.Data.Clip.MediaType != "audio" || !env.Data.Clip.StreamCopy || env.Data.Clip.Transcoded {
		t.Fatalf("clip metadata = %+v", env.Data.Clip)
	}
}

func TestTranscriptLocateWritesVideoClipOut(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	argsPath := filepath.Join(dir, "ffmpeg-args.txt")
	installFakeFFmpegRecorderForCLITest(t, dir, argsPath, "video clip")
	video := filepath.Join(dir, "episode.mp4")
	clipOut := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(video, []byte("fake video"), 0o644); err != nil {
		t.Fatalf("write video: %v", err)
	}
	saveLocateRecord(t, jobstore.Record{
		JobKey:     "locate-video-clip",
		Status:     jobstore.StatusCompleted,
		SourcePath: video,
		RawResponse: json.RawMessage(`{
			"language_code":"en",
			"text":"Hello video.",
			"words":[
				{"text":"Hello","start":1.2,"end":1.4,"type":"word"},
				{"text":"video.","start":1.5,"end":1.8,"type":"word"}
			],
			"transcription_id":"tx_locate"
		}`),
	})

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--json",
		"transcripts", "locate", video,
		"--text", "Hello video",
		"--clip-out", clipOut,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	if b, err := os.ReadFile(clipOut); err != nil || string(b) != "video clip" {
		t.Fatalf("clip content = %q, err=%v", string(b), err)
	}

	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			Clip *struct {
				SourcePath string `json:"source_path"`
				OutputPath string `json:"output_path"`
				MediaType  string `json:"media_type"`
				StreamCopy bool   `json:"stream_copy"`
				Transcoded bool   `json:"transcoded"`
			} `json:"clip"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if !env.OK || env.Data.Clip == nil {
		t.Fatalf("locate JSON = %+v, want video clip metadata", env)
	}
	if env.Data.Clip.SourcePath != video || env.Data.Clip.OutputPath != clipOut || env.Data.Clip.MediaType != "video" || env.Data.Clip.StreamCopy || !env.Data.Clip.Transcoded {
		t.Fatalf("clip metadata = %+v, want video transcode", env.Data.Clip)
	}

	args := "\n" + mustReadString(t, argsPath)
	for _, want := range []string{
		"\n-map\n0:v:0\n",
		"\n-map\n0:a:0?\n",
		"\n-c:v\nlibx264\n",
		"\n-c:a\naac\n",
	} {
		if !strings.Contains(args, want) {
			t.Fatalf("ffmpeg args = %q, want %q", args, want)
		}
	}
}

func TestTranscriptLocateVideoSourceCanWriteAudioClipOut(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	argsPath := filepath.Join(dir, "ffmpeg-args.txt")
	installFakeFFmpegRecorderForCLITest(t, dir, argsPath, "audio clip")
	video := filepath.Join(dir, "episode.mp4")
	clipOut := filepath.Join(dir, "clip.mp3")
	if err := os.WriteFile(video, []byte("fake video"), 0o644); err != nil {
		t.Fatalf("write video: %v", err)
	}
	saveLocateRecord(t, jobstore.Record{
		JobKey:     "locate-video-audio-clip",
		Status:     jobstore.StatusCompleted,
		SourcePath: video,
		RawResponse: json.RawMessage(`{
			"language_code":"en",
			"text":"Hello video.",
			"words":[
				{"text":"Hello","start":1.2,"end":1.4,"type":"word"},
				{"text":"video.","start":1.5,"end":1.8,"type":"word"}
			],
			"transcription_id":"tx_locate"
		}`),
	})

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--json",
		"transcripts", "locate", video,
		"--text", "Hello video",
		"--clip-out", clipOut,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}

	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			Clip *struct {
				MediaType  string `json:"media_type"`
				StreamCopy bool   `json:"stream_copy"`
				Transcoded bool   `json:"transcoded"`
			} `json:"clip"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if !env.OK || env.Data.Clip == nil || env.Data.Clip.MediaType != "audio" || !env.Data.Clip.StreamCopy || env.Data.Clip.Transcoded {
		t.Fatalf("clip metadata = %+v, want audio stream copy", env.Data.Clip)
	}

	args := "\n" + mustReadString(t, argsPath)
	for _, want := range []string{
		"\n-vn\n",
		"\n-c\ncopy\n",
	} {
		if !strings.Contains(args, want) {
			t.Fatalf("ffmpeg args = %q, want %q", args, want)
		}
	}
}

func TestTranscriptLocateWritesClipSubtitles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	installFakeFFmpegForCLITest(t, dir)
	audio := filepath.Join(dir, "episode.mp3")
	clipOut := filepath.Join(dir, "clip.mp3")
	if err := os.WriteFile(audio, []byte("fake audio"), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	saveLocateRecord(t, jobstore.Record{
		JobKey:     "locate-clip-subtitles",
		Status:     jobstore.StatusCompleted,
		SourcePath: audio,
		RawResponse: json.RawMessage(`{
			"language_code":"en",
			"text":"Before Hello world after.",
			"words":[
				{"text":"Before","start":1.0,"end":1.1,"type":"word"},
				{"text":"Hello","start":1.2,"end":1.4,"type":"word"},
				{"text":"world.","start":1.5,"end":1.8,"type":"word"},
				{"text":"after.","start":2.0,"end":2.2,"type":"word"}
			],
			"transcription_id":"tx_locate"
		}`),
	})

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--json",
		"transcripts", "locate", audio,
		"--text", "Hello world",
		"--clip-out", clipOut,
		"--clip-subtitles",
		"--clip-subtitle-format", "srt",
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	subtitlePath := filepath.Join(dir, "clip.srt")
	subtitle, err := os.ReadFile(subtitlePath)
	if err != nil {
		t.Fatalf("read clip subtitle: %v", err)
	}
	want := "1\n00:00:00,000 --> 00:00:00,600\nHello world.\n\n"
	if string(subtitle) != want {
		t.Fatalf("clip subtitle = %q, want %q", string(subtitle), want)
	}

	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			SubtitleOutputs []struct {
				Format            string   `json:"format"`
				OutputPath        string   `json:"output_path"`
				CueCount          int      `json:"cue_count"`
				SpeakerLabels     []string `json:"speaker_labels"`
				TimeOffsetSeconds float64  `json:"time_offset_seconds"`
			} `json:"subtitle_outputs"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if !env.OK || len(env.Data.SubtitleOutputs) != 1 {
		t.Fatalf("locate JSON = %+v, want one subtitle output", env)
	}
	output := env.Data.SubtitleOutputs[0]
	if output.Format != "srt" || output.OutputPath != subtitlePath || output.CueCount != 1 || output.TimeOffsetSeconds != 1.2 {
		t.Fatalf("subtitle output = %+v", output)
	}
	if len(output.SpeakerLabels) != 0 {
		t.Fatalf("speaker labels = %#v, want empty", output.SpeakerLabels)
	}
}

func TestTranscriptLocateClipOutRequiresSingleReturnedMatch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	audio := filepath.Join(dir, "episode.mp3")
	if err := os.WriteFile(audio, []byte("fake audio"), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	saveLocateRecord(t, jobstore.Record{
		JobKey:     "locate-many",
		Status:     jobstore.StatusCompleted,
		SourcePath: audio,
		RawResponse: json.RawMessage(`{
			"language_code":"en",
			"text":"again again.",
			"words":[
				{"text":"again","start":1.0,"end":1.1,"type":"word"},
				{"text":"again","start":2.0,"end":2.1,"type":"word"}
			],
			"transcription_id":"tx_locate"
		}`),
	})

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"transcripts", "locate", audio,
		"--text", "again",
		"--clip-out", filepath.Join(dir, "clip.mp3"),
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err == nil {
		t.Fatal("Execute() error = nil, want multiple-match clip error")
	}
	if !strings.Contains(stderr.String(), "--clip-out requires exactly one located match") {
		t.Fatalf("stderr = %q, want single-match guidance", stderr.String())
	}
}

func TestTranscriptLocateClipOutRequiresForceToOverwrite(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	installFakeFFmpegForCLITest(t, dir)
	audio := filepath.Join(dir, "episode.mp3")
	clipOut := filepath.Join(dir, "clip.mp3")
	if err := os.WriteFile(audio, []byte("fake audio"), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	if err := os.WriteFile(clipOut, []byte("existing"), 0o644); err != nil {
		t.Fatalf("write existing clip: %v", err)
	}
	saveLocateRecord(t, jobstore.Record{
		JobKey:     "locate-overwrite",
		Status:     jobstore.StatusCompleted,
		SourcePath: audio,
		RawResponse: json.RawMessage(`{
			"language_code":"en",
			"text":"Hello.",
			"words":[{"text":"Hello","start":1.0,"end":1.1,"type":"word"}],
			"transcription_id":"tx_locate"
		}`),
	})

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"transcripts", "locate", audio,
		"--text", "Hello",
		"--clip-out", clipOut,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err == nil {
		t.Fatal("Execute() error = nil, want overwrite error")
	}
	if !strings.Contains(stderr.String(), "use --force to overwrite") {
		t.Fatalf("stderr = %q, want overwrite guidance", stderr.String())
	}
}

func TestTranscriptLocateClipOutRequiresExistingSourceAudio(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	audio := filepath.Join(dir, "missing.mp3")
	saveLocateRecord(t, jobstore.Record{
		JobKey:     "locate-missing-audio",
		Status:     jobstore.StatusCompleted,
		SourcePath: audio,
		RawResponse: json.RawMessage(`{
			"language_code":"en",
			"text":"Hello.",
			"words":[{"text":"Hello","start":1.0,"end":1.1,"type":"word"}],
			"transcription_id":"tx_locate"
		}`),
	})

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"transcripts", "locate", audio,
		"--text", "Hello",
		"--clip-out", filepath.Join(dir, "clip.mp3"),
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err == nil {
		t.Fatal("Execute() error = nil, want missing source media error")
	}
	if !strings.Contains(stderr.String(), "could not read source media "+audio) {
		t.Fatalf("stderr = %q, want source media error", stderr.String())
	}
}

func TestTranscriptEditDryRunJSONPlansDeletedWordsWithoutFFmpeg(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	source := filepath.Join(dir, "episode.wav")
	if err := os.WriteFile(source, []byte("source audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	hash, err := jobstore.FileSHA256(source)
	if err != nil {
		t.Fatal(err)
	}
	jobKey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	transcriptPath := filepath.Join(dir, "episode.transcript.md")
	raw, err := json.Marshal(timedEditTranscript(t))
	if err != nil {
		t.Fatal(err)
	}
	saveLocateRecord(t, jobstore.Record{JobKey: jobKey, Status: jobstore.StatusCompleted, AudioSHA256: hash, SourcePath: source, OutputPath: transcriptPath, RawResponse: raw})
	markdown := "---\njob_key: \"" + jobKey + "\"\n---\n\n# Episode\n\n## Transcript\n\nHello again.\n"
	if err := os.WriteFile(transcriptPath, []byte(markdown), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	err = Execute(context.Background(), []string{"--json", "transcripts", "edit", transcriptPath, "--dry-run"}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v, stderr=%s", err, stderr.String())
	}
	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			JobKey string `json:"job_key"`
			DryRun bool   `json:"dry_run"`
			Plan   struct {
				DeletedWords   int              `json:"deleted_words"`
				RetainedSlices []map[string]any `json:"retained_slices"`
			} `json:"plan"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("decode stdout: %v\n%s", err, stdout.String())
	}
	if !env.OK || !env.Data.DryRun || env.Data.JobKey != jobKey || env.Data.Plan.DeletedWords != 1 || len(env.Data.Plan.RetainedSlices) != 2 {
		t.Fatalf("response = %+v", env)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
}

func TestTranscriptEditWritesSingleMediaOutput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	installFakeEditFFmpegForCLITest(t, dir)
	source := filepath.Join(dir, "episode.wav")
	outputPath := filepath.Join(dir, "episode.edited.wav")
	if err := os.WriteFile(source, []byte("source audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	hash, err := jobstore.FileSHA256(source)
	if err != nil {
		t.Fatal(err)
	}
	jobKey := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	transcriptPath := filepath.Join(dir, "episode.transcript.md")
	raw, err := json.Marshal(timedEditTranscript(t))
	if err != nil {
		t.Fatal(err)
	}
	saveLocateRecord(t, jobstore.Record{JobKey: jobKey, Status: jobstore.StatusCompleted, AudioSHA256: hash, SourcePath: source, OutputPath: transcriptPath, RawResponse: raw})
	markdown := "---\njob_key: \"" + jobKey + "\"\n---\n\n## Transcript\n\nHello again.\n"
	if err := os.WriteFile(transcriptPath, []byte(markdown), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	err = Execute(context.Background(), []string{"transcripts", "edit", transcriptPath, "--out", outputPath}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v, stderr=%s", err, stderr.String())
	}
	if got := mustReadString(t, outputPath); got != "edited" {
		t.Fatalf("output = %q, want edited", got)
	}
	if !strings.Contains(stdout.String(), "Wrote "+outputPath) {
		t.Fatalf("stdout = %q, want output path", stdout.String())
	}
}

func TestTranscriptEditWritesAlignedMultitrackOutputs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	installFakeEditFFmpegForCLITest(t, dir)
	host := filepath.Join(dir, "host.wav")
	guest := filepath.Join(dir, "guest.wav")
	for path, content := range map[string]string{host: "host audio", guest: "guest audio"} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tracks := []audiomerge.Track{{Name: "Host", Path: host}, {Name: "Guest", Path: guest, Offset: 500 * time.Millisecond}}
	hash, err := audiomerge.ContentHash(tracks)
	if err != nil {
		t.Fatal(err)
	}
	jobKey := "1111111111111111111111111111111111111111111111111111111111111111"
	transcriptPath := filepath.Join(dir, "tracks.transcript.md")
	raw, err := json.Marshal(timedEditTranscript(t))
	if err != nil {
		t.Fatal(err)
	}
	saveLocateRecord(t, jobstore.Record{
		JobKey:      jobKey,
		Status:      jobstore.StatusCompleted,
		AudioSHA256: hash,
		OutputPath:  transcriptPath,
		RawResponse: raw,
		RemoteRequest: jobstore.RemoteRequest{
			UseMultiChannel: true,
		},
		InputTracks: []jobstore.InputTrack{
			{Name: "Host", Path: host},
			{Name: "Guest", Path: guest, OffsetNanos: int64(500 * time.Millisecond)},
		},
	})
	markdown := "---\njob_key: \"" + jobKey + "\"\n---\n\n## Transcript\n\nHello again.\n"
	if err := os.WriteFile(transcriptPath, []byte(markdown), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(dir, "edited")
	if err := os.Mkdir(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	err = Execute(context.Background(), []string{"transcripts", "edit", transcriptPath, "--out-dir", outDir}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v, stderr=%s", err, stderr.String())
	}
	for _, path := range []string{filepath.Join(outDir, "host.edited.wav"), filepath.Join(outDir, "guest.edited.wav")} {
		if got := mustReadString(t, path); got != "edited" {
			t.Fatalf("%s = %q, want edited", path, got)
		}
	}
}

func TestTranscriptEditRejectsChangedSourceMedia(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	source := filepath.Join(dir, "episode.wav")
	if err := os.WriteFile(source, []byte("changed source"), 0o644); err != nil {
		t.Fatal(err)
	}
	jobKey := "2222222222222222222222222222222222222222222222222222222222222222"
	transcriptPath := filepath.Join(dir, "episode.transcript.md")
	raw, err := json.Marshal(timedEditTranscript(t))
	if err != nil {
		t.Fatal(err)
	}
	saveLocateRecord(t, jobstore.Record{JobKey: jobKey, Status: jobstore.StatusCompleted, AudioSHA256: "stale", SourcePath: source, OutputPath: transcriptPath, RawResponse: raw})
	if err := os.WriteFile(transcriptPath, []byte("---\njob_key: \""+jobKey+"\"\n---\n\n## Transcript\n\nHello again.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	err = Execute(context.Background(), []string{"transcripts", "edit", transcriptPath, "--dry-run"}, strings.NewReader(""), &stdout, &stderr, "test")
	if err == nil || !strings.Contains(stderr.String(), "changed since transcription") {
		t.Fatalf("error = %v, stderr=%q, want source drift error", err, stderr.String())
	}
}

func TestTranscriptEditReadsMarkdownFromStdinUsingEmbeddedJobKey(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	source := filepath.Join(dir, "episode.wav")
	if err := os.WriteFile(source, []byte("source audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	hash, err := jobstore.FileSHA256(source)
	if err != nil {
		t.Fatal(err)
	}
	jobKey := "3333333333333333333333333333333333333333333333333333333333333333"
	raw, err := json.Marshal(timedEditTranscript(t))
	if err != nil {
		t.Fatal(err)
	}
	saveLocateRecord(t, jobstore.Record{JobKey: jobKey, Status: jobstore.StatusCompleted, AudioSHA256: hash, SourcePath: source, RawResponse: raw})
	markdown := "---\njob_key: \"" + jobKey + "\"\n---\n\n## Transcript\n\nHello again.\n"

	var stdout, stderr bytes.Buffer
	err = Execute(context.Background(), []string{"transcripts", "edit", "-", "--dry-run"}, strings.NewReader(markdown), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v, stderr=%s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "No files written.") {
		t.Fatalf("stdout = %q, want dry-run summary", stdout.String())
	}
}

func timedEditTranscript(t *testing.T) *sdk.Transcript {
	t.Helper()
	duration := 5.0
	start0, end0 := 1.0, 1.2
	start1, end1 := 2.0, 2.2
	start2, end2 := 3.0, 3.2
	return &sdk.Transcript{
		AudioDurationSecs: &duration,
		Words: []sdk.TranscriptWord{
			{Text: "Hello", Type: "word", Start: &start0, End: &end0},
			{Text: "remove", Type: "word", Start: &start1, End: &end1},
			{Text: "again.", Type: "word", Start: &start2, End: &end2},
		},
	}
}

func TestTranscribeRejectsMoreSpeakerNamesThanExplicitSpeakers(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")

	audio := filepath.Join(t.TempDir(), "episode.mp3")
	if err := os.WriteFile(audio, []byte("fake audio"), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"transcribe", audio,
		"--speakers", "1",
		"--speaker-name", "Emilio",
		"--speaker-name", "Guest",
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err == nil {
		t.Fatal("Execute() error = nil, want speaker count validation error")
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}
	if !strings.Contains(stderr.String(), "--speakers must be at least the number of speaker names") {
		t.Fatalf("stderr = %q, want speaker count validation error", stderr.String())
	}
}

func saveLocateRecord(t *testing.T, record jobstore.Record) {
	t.Helper()
	if _, err := jobstore.Save(record); err != nil {
		t.Fatalf("Save(%s) error = %v", record.JobKey, err)
	}
}

func installFakeFFmpegForCLITest(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "ffmpeg")
	script := `#!/bin/sh
last=
for arg do
  last="$arg"
done
printf clip > "$last"
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", dir)
}

func installFakeEditFFmpegForCLITest(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "ffmpeg")
	script := `#!/bin/sh
for arg do
  case "$arg" in
    *.podscribe-*) printf edited > "$arg" ;;
  esac
done
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", dir)
}

func installFakeFFmpegRecorderForCLITest(t *testing.T, dir, argsPath, content string) {
	t.Helper()
	path := filepath.Join(dir, "ffmpeg")
	script := `#!/bin/sh
printf '%s\n' "$@" > "$FAKE_FFMPEG_ARGS"
last=
for arg do
  last="$arg"
done
printf '%s' "$FAKE_FFMPEG_CONTENT" > "$last"
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("FAKE_FFMPEG_ARGS", argsPath)
	t.Setenv("FAKE_FFMPEG_CONTENT", content)
}

func mustReadString(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func installFakeMergeTools(t *testing.T, dir, argsPath string) {
	t.Helper()
	ffprobe := filepath.Join(dir, "ffprobe")
	ffprobeScript := `#!/bin/sh
last=
for arg do
  last="$arg"
done
case "$last" in
  *emilio.wav) printf '10.0\n' ;;
  *guest.wav) printf '10.0\n' ;;
  *) printf '1.0\n' ;;
esac
`
	if err := os.WriteFile(ffprobe, []byte(ffprobeScript), 0o755); err != nil {
		t.Fatalf("write fake ffprobe: %v", err)
	}

	ffmpeg := filepath.Join(dir, "ffmpeg")
	ffmpegScript := fmt.Sprintf(`#!/bin/sh
: > %q
last=
for arg do
  printf '%%s\n' "$arg" >> %q
  last="$arg"
done
printf 'merged audio' > "$last"
`, argsPath, argsPath)
	if err := os.WriteFile(ffmpeg, []byte(ffmpegScript), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", dir)
}

func installFakeVideoAudioExtractor(t *testing.T, dir, argsPath, content string) {
	t.Helper()
	ffmpeg := filepath.Join(dir, "ffmpeg")
	ffmpegScript := fmt.Sprintf(`#!/bin/sh
: > %q
last=
for arg do
  printf '%%s\n' "$arg" >> %q
  last="$arg"
done
printf %%s %q > "$last"
`, argsPath, argsPath, content)
	if err := os.WriteFile(ffmpeg, []byte(ffmpegScript), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", dir)
}

func newTranscribeTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/user" {
			_, _ = w.Write([]byte(`{"user_id":"user_test","seat_type":"workspace_admin","created_at":1,"xi_api_key":"should-not-be-used"}`))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/speech-to-text" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatalf("MultipartReader() error = %v", err)
		}
		var sawFile bool
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("NextPart() error = %v", err)
			}
			if part.FormName() == "file" {
				sawFile = true
			}
			if _, err := io.Copy(io.Discard, part); err != nil {
				t.Fatalf("read multipart part: %v", err)
			}
		}
		if !sawFile {
			t.Fatal("multipart request did not include file")
		}
		_, _ = w.Write([]byte(`{"language_code":"en","text":"Hello world.","words":[{"text":"Hello","start":1.2,"end":1.4,"type":"word"},{"text":"world.","start":1.5,"end":1.8,"type":"word"}],"transcription_id":"tx_123"}`))
	}))
}

func newTranscribeFieldsTestServer(t *testing.T, fields *map[string][]string, response string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/user" {
			_, _ = w.Write([]byte(`{"user_id":"user_test","seat_type":"workspace_admin","created_at":1,"xi_api_key":"should-not-be-used"}`))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/speech-to-text" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatalf("MultipartReader() error = %v", err)
		}
		gotFields := make(map[string][]string)
		var sawFile bool
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("NextPart() error = %v", err)
			}
			if part.FormName() == "file" {
				sawFile = true
				if _, err := io.Copy(io.Discard, part); err != nil {
					t.Fatalf("read multipart file part: %v", err)
				}
				continue
			}
			b, err := io.ReadAll(part)
			if err != nil {
				t.Fatalf("read multipart field: %v", err)
			}
			gotFields[part.FormName()] = append(gotFields[part.FormName()], string(b))
		}
		if !sawFile {
			t.Fatal("multipart request did not include file")
		}
		*fields = gotFields
		_, _ = w.Write([]byte(response))
	}))
}

func newCacheTestServer(t *testing.T) (*httptest.Server, *int) {
	t.Helper()
	postCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/user" {
			_, _ = w.Write([]byte(`{"user_id":"user_test","seat_type":"workspace_admin","created_at":1,"xi_api_key":"should-not-be-used"}`))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/speech-to-text" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		postCount++
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatalf("MultipartReader() error = %v", err)
		}
		fields := make(map[string][]string)
		var sawFile bool
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("NextPart() error = %v", err)
			}
			if part.FormName() == "file" {
				sawFile = true
				if _, err := io.Copy(io.Discard, part); err != nil {
					t.Fatalf("read multipart file part: %v", err)
				}
				continue
			}
			b, err := io.ReadAll(part)
			if err != nil {
				t.Fatalf("read multipart field: %v", err)
			}
			fields[part.FormName()] = append(fields[part.FormName()], string(b))
		}
		if !sawFile {
			t.Fatal("multipart request did not include file")
		}
		if strings.Join(fields["webhook"], "|") == "true" {
			_, _ = w.Write([]byte(`{"message":"Request accepted. Transcription result will be sent to the webhook.","request_id":"req_webhook","transcription_id":"tx_webhook_ack"}`))
			return
		}
		_, _ = w.Write([]byte(`{"language_code":"en","text":"Hello world.","words":[{"text":"Hello","start":1.2,"end":1.4,"type":"word"},{"text":"world.","start":1.5,"end":1.8,"type":"word"}],"transcription_id":"tx_123"}`))
	}))
	return server, &postCount
}

func newTranscribeQuotaTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/user" {
			_, _ = w.Write([]byte(`{"user_id":"user_test","seat_type":"workspace_admin","created_at":1,"xi_api_key":"should-not-be-used"}`))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/speech-to-text" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatalf("MultipartReader() error = %v", err)
		}
		var sawFile bool
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("NextPart() error = %v", err)
			}
			if part.FormName() == "file" {
				sawFile = true
			}
			if _, err := io.Copy(io.Discard, part); err != nil {
				t.Fatalf("read multipart part: %v", err)
			}
		}
		if !sawFile {
			t.Fatal("multipart request did not include file")
		}
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"detail":{"type":"invalid_request","code":"quota_exceeded","message":"This request exceeds your quota of 10000. You have 315 credits remaining, while 4366 credits are required for this request.","status":"quota_exceeded","request_id":"req_quota"}}`))
	}))
}
