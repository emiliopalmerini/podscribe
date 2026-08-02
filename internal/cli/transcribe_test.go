package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
	"github.com/emiliopalmerini/podscribe/internal/jobstore"
)

const preparedTranscriptJSON = `{"language_code":"en","text":"Hello world.","words":[{"text":"Hello","start":1.2,"end":1.4,"type":"word"},{"text":"world.","start":1.5,"end":1.8,"type":"word"}],"transcription_id":"tx_123"}`

type transcribeCapture struct {
	posts    int
	filename string
	media    []byte
	fields   map[string][]string
}

func TestTranscribeWritesNormalizedJSONAndDirectlyUploadsVideo(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")
	t.Setenv("PATH", t.TempDir())
	video := filepath.Join(t.TempDir(), "episode.mp4")
	videoBytes := []byte("prepared video bytes")
	if err := os.WriteFile(video, videoBytes, 0o644); err != nil {
		t.Fatalf("write video: %v", err)
	}
	capture := &transcribeCapture{}
	server := newPreparedMediaServer(t, capture)
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", video,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	assertNormalizedTranscript(t, stdout.Bytes())
	if capture.filename != "episode.mp4" || !bytes.Equal(capture.media, videoBytes) {
		t.Fatalf("upload = %q %q, want unchanged episode.mp4", capture.filename, capture.media)
	}
	if got := strings.Join(capture.fields["file_format"], "|"); got != "other" {
		t.Fatalf("file_format = %q, want other", got)
	}
	if strings.Contains(stdout.String(), "Uploading") || strings.Contains(stdout.String(), "Cache") {
		t.Fatalf("stdout contains diagnostics: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "Uploading "+video) {
		t.Fatalf("stderr = %q, want upload diagnostic", stderr.String())
	}
	if _, err := os.Stat(strings.TrimSuffix(video, filepath.Ext(video)) + ".transcript.md"); !os.IsNotExist(err) {
		t.Fatalf("unexpected Markdown output: %v", err)
	}

	entries, err := jobstore.List()
	if err != nil || len(entries) != 1 {
		t.Fatalf("jobstore.List() = %+v, %v", entries, err)
	}
	if entries[0].Record.InputContract != jobstore.PreparedMediaInputContract {
		t.Fatalf("input contract = %q", entries[0].Record.InputContract)
	}
	if entries[0].Record.RemoteRequest.FileFormat != "other" || entries[0].Record.RemoteRequest.UseMultiChannel {
		t.Fatalf("remote request = %+v", entries[0].Record.RemoteRequest)
	}
	if len(entries[0].Record.InputTracks) != 0 {
		t.Fatalf("new record contains deprecated input tracks: %+v", entries[0].Record.InputTracks)
	}
}

func TestTranscribeStdinUsesExactInputNameAndCleansSpool(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")
	tempDir := t.TempDir()
	t.Setenv("TMPDIR", tempDir)
	capture := &transcribeCapture{}
	server := newPreparedMediaServer(t, capture)
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--quiet",
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", "-",
		"--input-name", "episode.flac",
	}, strings.NewReader("streamed flac bytes"), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	assertNormalizedTranscript(t, stdout.Bytes())
	if capture.filename != "episode.flac" || string(capture.media) != "streamed flac bytes" {
		t.Fatalf("upload = %q %q", capture.filename, capture.media)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want quiet", stderr.String())
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatalf("ReadDir() error = %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("temporary spool files remain: %+v", entries)
	}
}

func TestTranscribeRejectsEmptyStdin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")
	capture := &transcribeCapture{}
	server := newPreparedMediaServer(t, capture)
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", "-",
		"--input-name", "episode.flac",
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err == nil || apperr.Code(err) != apperr.CodeInvalidInput || !strings.Contains(stderr.String(), "stdin is empty") {
		t.Fatalf("error = %v; stderr = %q", err, stderr.String())
	}
	if stdout.Len() != 0 || capture.posts != 0 {
		t.Fatalf("stdout = %q; posts = %d", stdout.String(), capture.posts)
	}
}

func TestTranscribeValidatesArgumentsAndAuthBeforeReadingStdin(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{
			name: "file format",
			args: []string{"--api-key", "test-key", "transcribe", "-", "--input-name", "episode.flac", "--file-format", "wav"},
		},
		{
			name: "authentication",
			args: []string{"transcribe", "-", "--input-name", "episode.flac"},
		},
		{
			name: "JSON status mode",
			args: []string{"--json", "--api-key", "test-key", "transcribe", "-", "--input-name", "episode.flac"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("ELEVENLABS_API_KEY", "")
			in := &countingReader{data: []byte("must not be read")}
			var stdout, stderr bytes.Buffer
			if err := Execute(context.Background(), tc.args, in, &stdout, &stderr, "test"); err == nil {
				t.Fatal("Execute() error = nil")
			}
			if in.reads != 0 {
				t.Fatalf("stdin reads = %d, want 0", in.reads)
			}
		})
	}
}

func TestTranscribeRejectsInvalidRemoteAuthBeforeReadingStdin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/user" {
			t.Fatalf("unexpected request after auth failure: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"detail":{"status":"invalid_api_key","message":"Invalid API key"}}`))
	}))
	defer server.Close()
	in := &countingReader{data: []byte("must not be read")}

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--api-key", "invalid-key",
		"--base-url", server.URL,
		"transcribe", "-",
		"--input-name", "episode.flac",
	}, in, &stdout, &stderr, "test")
	if err == nil || apperr.Code(err) != apperr.CodeAuth {
		t.Fatalf("Execute() error = %v", err)
	}
	if in.reads != 0 {
		t.Fatalf("stdin reads = %d, want 0", in.reads)
	}
}

func TestTranscribeRejectsOutputDirectoryBeforeReadingStdin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	outDir := t.TempDir()
	in := &countingReader{data: []byte("must not be read")}
	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"transcribe", "-",
		"--input-name", "episode.flac",
		"--out", outDir,
		"--overwrite",
	}, in, &stdout, &stderr, "test")
	if err == nil || apperr.Code(err) != apperr.CodeInvalidInput || !strings.Contains(stderr.String(), "directory") {
		t.Fatalf("error = %v; stderr = %q", err, stderr.String())
	}
	if in.reads != 0 {
		t.Fatalf("stdin reads = %d, want 0", in.reads)
	}
}

func TestTranscribeOutWritesSameJSONAndLeavesStdoutEmpty(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")
	media := filepath.Join(t.TempDir(), "episode.mp3")
	if err := os.WriteFile(media, []byte("prepared audio"), 0o644); err != nil {
		t.Fatalf("write media: %v", err)
	}
	outPath := filepath.Join(t.TempDir(), "episode.json")
	capture := &transcribeCapture{}
	server := newPreparedMediaServer(t, capture)
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", media,
		"--out", outPath,
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}
	b, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	assertNormalizedTranscript(t, b)
	entries, err := jobstore.List()
	if err != nil || len(entries) != 1 {
		t.Fatalf("jobstore.List() = %+v, %v", entries, err)
	}
	if entries[0].Record.OutputPath != "" || entries[0].Record.RawOutputPath != outPath {
		t.Fatalf("cached output paths = output %q raw %q", entries[0].Record.OutputPath, entries[0].Record.RawOutputPath)
	}
	if !strings.Contains(stderr.String(), "Wrote "+outPath) {
		t.Fatalf("stderr = %q, want output diagnostic", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	err = Execute(context.Background(), []string{
		"--quiet",
		"--api-key", "rotated-key",
		"--base-url", server.URL,
		"transcribe", media,
		"--out", "-",
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute(--out -) error = %v", err)
	}
	if !bytes.Equal(stdout.Bytes(), b) {
		t.Fatalf("--out - = %q, want %q", stdout.Bytes(), b)
	}
	if capture.posts != 1 {
		t.Fatalf("transcription POSTs = %d, want cache reuse", capture.posts)
	}
}

func TestTranscribeSendsPreparedMultichannelOptions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")
	media := filepath.Join(t.TempDir(), "episode.pcm")
	if err := os.WriteFile(media, []byte("prepared PCM"), 0o644); err != nil {
		t.Fatalf("write media: %v", err)
	}
	capture := &transcribeCapture{}
	server := newPreparedMediaServer(t, capture)
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"--quiet",
		"--api-key", "test-key",
		"--base-url", server.URL,
		"transcribe", media,
		"--multi-channel",
		"--file-format", "pcm_s16le_16",
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	for name, want := range map[string]string{
		"use_multi_channel":         "true",
		"multichannel_output_style": "combined",
		"file_format":               "pcm_s16le_16",
	} {
		if got := strings.Join(capture.fields[name], "|"); got != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}
	entries, err := jobstore.List()
	if err != nil || len(entries) != 1 {
		t.Fatalf("jobstore.List() = %+v, %v", entries, err)
	}
	remote := entries[0].Record.RemoteRequest
	if !remote.UseMultiChannel || remote.MultichannelOutputStyle != "combined" || remote.FileFormat != "pcm_s16le_16" {
		t.Fatalf("remote request = %+v", remote)
	}
}

func TestTranscribeCachesBeforeWritingToBrokenPipe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ELEVENLABS_API_KEY", "")
	media := filepath.Join(t.TempDir(), "episode.mp3")
	if err := os.WriteFile(media, []byte("prepared audio"), 0o644); err != nil {
		t.Fatalf("write media: %v", err)
	}
	capture := &transcribeCapture{}
	server := newPreparedMediaServer(t, capture)
	defer server.Close()
	args := []string{"--quiet", "--api-key", "test-key", "--base-url", server.URL, "transcribe", media}

	var stderr bytes.Buffer
	if err := Execute(context.Background(), args, strings.NewReader(""), brokenWriter{}, &stderr, "test"); err == nil {
		t.Fatal("Execute() error = nil, want broken pipe")
	}
	var stdout bytes.Buffer
	stderr.Reset()
	if err := Execute(context.Background(), args, strings.NewReader(""), &stdout, &stderr, "test"); err != nil {
		t.Fatalf("cached Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	assertNormalizedTranscript(t, stdout.Bytes())
	if capture.posts != 1 {
		t.Fatalf("transcription POSTs = %d, want 1", capture.posts)
	}
}

func TestTranscribeRemovedFlagsAndSubmitCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := Execute(context.Background(), []string{"transcribe", "--help"}, strings.NewReader(""), &stdout, &stderr, "test"); err != nil {
		t.Fatalf("transcribe help error = %v", err)
	}
	for _, removed := range []string{"--track", "--track-offset", "--track-mixdown", "--raw-out", "--webhook", "--clip-out"} {
		if strings.Contains(stdout.String(), removed) {
			t.Fatalf("transcribe help still contains %s", removed)
		}
	}
	stdout.Reset()
	if err := Execute(context.Background(), []string{"submit", "--help"}, strings.NewReader(""), &stdout, &stderr, "test"); err != nil {
		t.Fatalf("submit help error = %v", err)
	}
	if !strings.Contains(stdout.String(), "Submit") {
		t.Fatalf("submit help = %q", stdout.String())
	}
	if strings.Contains(stdout.String(), "--multi-channel") {
		t.Fatalf("submit help advertises unsupported multichannel webhooks: %q", stdout.String())
	}
}

func newPreparedMediaServer(t *testing.T, capture *transcribeCapture) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/user" {
			_, _ = w.Write([]byte(`{"user_id":"user_test","seat_type":"workspace_admin","created_at":1}`))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/speech-to-text" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		capture.posts++
		capture.fields = make(map[string][]string)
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
				capture.filename = part.FileName()
				capture.media = append([]byte(nil), b...)
				continue
			}
			capture.fields[part.FormName()] = append(capture.fields[part.FormName()], string(b))
		}
		_, _ = w.Write([]byte(preparedTranscriptJSON))
	}))
}

func assertNormalizedTranscript(t *testing.T, b []byte) {
	t.Helper()
	if len(b) == 0 || b[len(b)-1] != '\n' || bytes.HasSuffix(b, []byte("\n\n")) {
		t.Fatalf("transcript output must end in one newline: %q", b)
	}
	var transcript map[string]any
	if err := json.Unmarshal(b, &transcript); err != nil {
		t.Fatalf("transcript output is not JSON: %v\n%s", err, b)
	}
	if _, wrapped := transcript["ok"]; wrapped || transcript["transcription_id"] != "tx_123" || transcript["text"] != "Hello world." {
		t.Fatalf("transcript output = %#v", transcript)
	}
}

type countingReader struct {
	data  []byte
	reads int
}

func (r *countingReader) Read(p []byte) (int, error) {
	r.reads++
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) {
	return 0, errors.New("broken pipe")
}
