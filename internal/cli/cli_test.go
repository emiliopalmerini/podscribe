package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
	"github.com/emiliopalmerini/podscribe/internal/credentials"
	"github.com/emiliopalmerini/podscribe/internal/jobstore"
)

func TestDoctorJSONWithoutAuth(t *testing.T) {
	setCLITestHome(t)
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

func TestCLIUsageErrorsAreInvalidInput(t *testing.T) {
	setCLITestHome(t)
	for _, args := range [][]string{{"unknown-command"}, {"--unknown-flag"}, {"doctor", "unexpected"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := Execute(context.Background(), args, strings.NewReader(""), &stdout, &stderr, "test")
			if got := apperr.Code(err); got != apperr.CodeInvalidInput {
				t.Fatalf("error code = %q, want %q; error=%v", got, apperr.CodeInvalidInput, err)
			}
		})
	}
}

func TestAPICredentialFlagsAreRemoved(t *testing.T) {
	setCLITestHome(t)
	for _, flag := range []string{"--api-key", "--base-url"} {
		var stdout, stderr bytes.Buffer
		err := Execute(context.Background(), []string{flag, "secret", "doctor"}, strings.NewReader(""), &stdout, &stderr, "test")
		if err == nil || apperr.Code(err) != apperr.CodeInvalidInput {
			t.Fatalf("%s error = %v", flag, err)
		}
	}
}

func TestInitStoresCredentialOutsideConfig(t *testing.T) {
	home := setCLITestHome(t)
	t.Setenv("ELEVENLABS_API_KEY", "")
	store := &recordingCredentialStore{values: map[string]string{}}
	var stdout, stderr bytes.Buffer
	err := execute(context.Background(), []string{"--profile", "work", "init", "--provider", "elevenlabs", "--region", "eu"}, strings.NewReader(""), &stdout, &stderr, "test", store, "", func(io.Reader, io.Writer) (string, error) {
		return "test-secret", nil
	})
	if err != nil {
		t.Fatalf("init error = %v", err)
	}
	if got := store.values["elevenlabs/work"]; got != "test-secret" {
		t.Fatalf("stored credential = %q", got)
	}
	b, err := os.ReadFile(filepath.Join(home, ".podscribe", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "test-secret") || strings.Contains(string(b), "api_key") {
		t.Fatalf("config contains credential: %s", b)
	}
}

func TestVersionFlags(t *testing.T) {
	for _, args := range [][]string{{"--version"}, {"-v"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if err := Execute(context.Background(), args, strings.NewReader(""), &stdout, &stderr, "test"); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if stdout.String() != "podscribe test\n" || stderr.Len() != 0 {
				t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
			}
		})
	}
}

func TestTranscriptRenderReadsStdinAndWritesOnlyArtifact(t *testing.T) {
	for _, tc := range []struct {
		format string
		args   []string
		want   string
	}{
		{
			format: "markdown",
			args:   []string{"--title", "Episode 12", "--source-file", "episode.mp3", "--timestamps"},
			want:   "[00:00:01] Hello world.",
		},
		{format: "srt", want: "00:00:01,200 --> 00:00:01,800"},
		{format: "vtt", want: "00:00:01.200 --> 00:00:01.800"},
	} {
		t.Run(tc.format, func(t *testing.T) {
			args := []string{"transcripts", "render", "--format", tc.format}
			args = append(args, tc.args...)
			var stdout, stderr bytes.Buffer
			err := Execute(context.Background(), args, strings.NewReader(preparedTranscriptJSON), &stdout, &stderr, "test")
			if err != nil {
				t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
			}
			if !strings.Contains(stdout.String(), tc.want) || !strings.Contains(stdout.String(), "Hello world.") {
				t.Fatalf("stdout = %q", stdout.String())
			}
			if stderr.Len() != 0 {
				t.Fatalf("stderr = %q", stderr.String())
			}
		})
	}
}

func TestTranscriptRenderRejectsJSONStatusMode(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{"--json", "transcripts", "render", "--format", "srt"}, strings.NewReader(preparedTranscriptJSON), &stdout, &stderr, "test")
	if err == nil || apperr.Code(err) != apperr.CodeInvalidInput {
		t.Fatalf("Execute() error = %v", err)
	}
	if !json.Valid(stdout.Bytes()) || stderr.Len() != 0 {
		t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestTranscriptGetWritesNormalizedJSON(t *testing.T) {
	setCLITestHome(t)
	t.Setenv("ELEVENLABS_API_KEY", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/speech-to-text/transcripts/tx_123" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(preparedTranscriptJSON))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := executeRemoteTest(context.Background(), []string{
		"transcripts", "get", "tx_123",
	}, strings.NewReader(""), &stdout, &stderr, "test", server.URL, "test-key")
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	assertNormalizedTranscript(t, stdout.Bytes())
}

func TestRequestGetRedactsProviderCredentialFields(t *testing.T) {
	setCLITestHome(t)
	t.Setenv("ELEVENLABS_API_KEY", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"xi_api_key":"returned-secret","message":"active-key was rejected"}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := executeRemoteTest(context.Background(), []string{"request", "get", "/v1/user"}, strings.NewReader(""), &stdout, &stderr, "test", server.URL, "active-key")
	if err != nil {
		t.Fatalf("request get error = %v", err)
	}
	for _, secret := range []string{"returned-secret", "active-key"} {
		if strings.Contains(stdout.String(), secret) {
			t.Fatalf("stdout leaked %q: %s", secret, stdout.String())
		}
	}
}

func TestRequestErrorRedactsActiveCredentialValue(t *testing.T) {
	setCLITestHome(t)
	t.Setenv("ELEVENLABS_API_KEY", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"detail":{"message":"credential active-key was rejected"}}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	_ = executeRemoteTest(context.Background(), []string{"request", "get", "/v1/test"}, strings.NewReader(""), &stdout, &stderr, "test", server.URL, "active-key")
	if strings.Contains(stderr.String(), "active-key") || !strings.Contains(stderr.String(), "[REDACTED]") {
		t.Fatalf("stderr did not redact active credential: %q", stderr.String())
	}
}

func TestTranscriptLocateUsesNeutralSourceAndExplicitJobKey(t *testing.T) {
	setCLITestHome(t)
	source := filepath.Join(t.TempDir(), "episode.mp4")
	if _, err := jobstore.Save(jobstore.Record{
		JobKey:     "locate-source",
		Status:     jobstore.StatusCompleted,
		SourcePath: source,
		RawResponse: json.RawMessage(`{
			"language_code":"en",
			"text":"Before Hello world after.",
			"words":[
				{"text":"Before","start":1.0,"end":1.1,"type":"word"},
				{"text":"Hello","start":1.2,"end":1.4,"type":"word"},
				{"text":"world.","start":1.5,"end":1.8,"type":"word"},
				{"text":"after.","start":2.0,"end":2.2,"type":"word"}
			]
		}`),
	}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{
		"transcripts", "locate", "--job-key", "locate-source", "--text", "Hello world",
	}, strings.NewReader(""), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("Execute() error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	for _, want := range []string{"Timestamp: 00:00:01.200", "Source: " + source, "Match: Hello world."} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("stdout = %q, want %q", stdout.String(), want)
		}
	}
	if strings.Contains(stdout.String(), "Audio:") || strings.Contains(stdout.String(), "Video:") {
		t.Fatalf("stdout uses media-specific terminology: %q", stdout.String())
	}
}

func TestTranscriptLocateHasNoClippingFlags(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := Execute(context.Background(), []string{"transcripts", "locate", "--help"}, strings.NewReader(""), &stdout, &stderr, "test"); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	for _, removed := range []string{"--clip-out", "--clip-subtitles", "--clip-subtitle-format", "--clip-subtitle-out", "--force"} {
		if strings.Contains(stdout.String(), removed) {
			t.Fatalf("locate help still contains %s", removed)
		}
	}
}

func TestSubmitAndImportWebhookCompleteCache(t *testing.T) {
	setCLITestHome(t)
	t.Setenv("ELEVENLABS_API_KEY", "")
	media := filepath.Join(t.TempDir(), "episode.mp3")
	if err := os.WriteFile(media, []byte("prepared audio"), 0o644); err != nil {
		t.Fatalf("write media: %v", err)
	}
	posts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/user" {
			_, _ = w.Write([]byte(`{"user_id":"user_test","seat_type":"workspace_admin","created_at":1}`))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/speech-to-text" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		posts++
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatalf("MultipartReader() error = %v", err)
		}
		fields := map[string]string{}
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
				t.Fatalf("read part: %v", err)
			}
			fields[part.FormName()] = string(b)
		}
		if fields["webhook"] != "true" {
			t.Fatalf("webhook field = %q", fields["webhook"])
		}
		_, _ = w.Write([]byte(`{"message":"accepted","request_id":"req_123","transcription_id":"tx_pending"}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := executeRemoteTest(context.Background(), []string{
		"--json",
		"submit", media,
	}, strings.NewReader(""), &stdout, &stderr, "test", server.URL, "test-key")
	if err != nil {
		t.Fatalf("submit error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	var submitted struct {
		Data struct {
			JobKey    string `json:"job_key"`
			AttemptID string `json:"attempt_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &submitted); err != nil || submitted.Data.JobKey == "" || submitted.Data.AttemptID == "" {
		t.Fatalf("submit JSON = %q, err=%v", stdout.String(), err)
	}

	stalePayload := `{"webhook_metadata":{"podscribe_job_key":"` + submitted.Data.JobKey + `","podscribe_attempt_id":"stale-attempt"},"data":` + preparedTranscriptJSON + `}`
	stdout.Reset()
	stderr.Reset()
	err = Execute(context.Background(), []string{"--json", "transcripts", "import-webhook", "-"}, strings.NewReader(stalePayload), &stdout, &stderr, "test")
	if err == nil || apperr.Code(err) != apperr.CodeInvalidInput {
		t.Fatalf("stale import error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}

	payload := `{"webhook_metadata":{"podscribe_job_key":"` + submitted.Data.JobKey + `","podscribe_attempt_id":"` + submitted.Data.AttemptID + `"},"data":` + preparedTranscriptJSON + `}`
	stdout.Reset()
	stderr.Reset()
	err = Execute(context.Background(), []string{"--json", "transcripts", "import-webhook", "-"}, strings.NewReader(payload), &stdout, &stderr, "test")
	if err != nil {
		t.Fatalf("import error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	err = executeRemoteTest(context.Background(), []string{
		"--quiet",
		"transcribe", media,
	}, strings.NewReader(""), &stdout, &stderr, "test", server.URL, "rotated-key")
	if err != nil {
		t.Fatalf("cached transcribe error = %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	assertNormalizedTranscript(t, stdout.Bytes())
	if posts != 1 {
		t.Fatalf("POSTs = %d, want only submit", posts)
	}
}

func TestTranscribeRejectsOutputPathMatchingSource(t *testing.T) {
	setCLITestHome(t)
	media := filepath.Join(t.TempDir(), "episode.mp3")
	original := []byte("prepared audio")
	if err := os.WriteFile(media, original, 0o644); err != nil {
		t.Fatalf("write media: %v", err)
	}
	var stdout, stderr bytes.Buffer
	err := Execute(context.Background(), []string{"transcribe", media, "--out", media, "--overwrite"}, strings.NewReader(""), &stdout, &stderr, "test")
	if err == nil || !strings.Contains(stderr.String(), "output path must differ from input path") {
		t.Fatalf("error=%v stderr=%q", err, stderr.String())
	}
	got, readErr := os.ReadFile(media)
	if readErr != nil || !bytes.Equal(got, original) {
		t.Fatalf("source changed: %q, %v", got, readErr)
	}
}

func setCLITestHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

type cliCredentialStore struct {
	secret string
}

type recordingCredentialStore struct {
	values map[string]string
}

func (s *recordingCredentialStore) Get(account string) (string, error) {
	secret, ok := s.values[account]
	if !ok {
		return "", credentials.ErrNotFound
	}
	return secret, nil
}

func (s *recordingCredentialStore) Set(account, secret string) error {
	s.values[account] = secret
	return nil
}

func (s *recordingCredentialStore) Delete(account string) error {
	if _, ok := s.values[account]; !ok {
		return credentials.ErrNotFound
	}
	delete(s.values, account)
	return nil
}

func (s cliCredentialStore) Get(string) (string, error) {
	if s.secret == "" {
		return "", credentials.ErrNotFound
	}
	return s.secret, nil
}

func (cliCredentialStore) Set(string, string) error { return nil }
func (cliCredentialStore) Delete(string) error      { return nil }

func executeRemoteTest(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer, version, endpoint, secret string) error {
	return execute(ctx, args, in, out, errOut, version, cliCredentialStore{secret: secret}, endpoint, nil)
}
