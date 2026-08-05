package jobstore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
	"github.com/emiliopalmerini/podscribe/internal/jsondecode"
)

const (
	SchemaVersion              = 1
	PreparedMediaInputContract = "podscribe:prepared-media:v2"

	StatusPending   = "pending"
	StatusSubmitted = "submitted"
	StatusCompleted = "completed"
	StatusFailed    = "failed"
)

type RemoteRequest struct {
	Model                   string   `json:"model"`
	FileFormat              string   `json:"file_format"`
	UploadName              string   `json:"upload_name"`
	Language                string   `json:"language,omitempty"`
	Diarize                 bool     `json:"diarize"`
	Speakers                int      `json:"speakers,omitempty"`
	Keyterms                []string `json:"keyterms,omitempty"`
	Clean                   bool     `json:"clean"`
	TagAudioEvents          bool     `json:"tag_audio_events"`
	TimestampsGranularity   string   `json:"timestamps_granularity"`
	UseMultiChannel         bool     `json:"use_multi_channel"`
	MultichannelOutputStyle string   `json:"multichannel_output_style,omitempty"`
}

type RenderRequest struct {
	Title        string   `json:"title,omitempty"`
	SourceFile   string   `json:"source_file,omitempty"`
	Model        string   `json:"model,omitempty"`
	Diarized     bool     `json:"diarized"`
	Timestamps   bool     `json:"timestamps"`
	SpeakerNames []string `json:"speaker_names,omitempty"`
}

type Record struct {
	SchemaVersion    int             `json:"schema_version"`
	JobKey           string          `json:"job_key"`
	Status           string          `json:"status"`
	AttemptID        string          `json:"attempt_id,omitempty"`
	AccountNamespace string          `json:"account_namespace"`
	BaseURL          string          `json:"base_url"`
	AudioSHA256      string          `json:"audio_sha256"`
	RequestHash      string          `json:"request_hash"`
	InputContract    string          `json:"input_contract,omitempty"`
	RemoteRequest    RemoteRequest   `json:"remote_request"`
	RenderRequest    RenderRequest   `json:"render_request"`
	SourcePath       string          `json:"source_path,omitempty"`
	OutputPath       string          `json:"output_path,omitempty"`
	RawOutputPath    string          `json:"raw_output_path,omitempty"`
	InputTracks      []InputTrack    `json:"input_tracks,omitempty"`
	TranscriptionID  string          `json:"transcription_id,omitempty"`
	WebhookRequestID string          `json:"webhook_request_id,omitempty"`
	RawResponse      json.RawMessage `json:"raw_response,omitempty"`
	LastErrorCode    string          `json:"last_error_code,omitempty"`
	LastErrorMessage string          `json:"last_error_message,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
	CompletedAt      *time.Time      `json:"completed_at,omitempty"`
}

type InputTrack struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	OffsetNanos int64  `json:"offset_nanos,omitempty"`
}

type Entry struct {
	Path   string
	Record Record
}

type pathRecord struct {
	JobKey        string `json:"job_key"`
	Status        string `json:"status"`
	SourcePath    string `json:"source_path"`
	OutputPath    string `json:"output_path"`
	RawOutputPath string `json:"raw_output_path"`
}

type comparablePath struct {
	clean     string
	canonical string
}

func Root() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", apperr.Wrap(apperr.CodeConfig, "could not determine home directory", err)
	}
	return filepath.Join(home, ".podscribe", "jobs", "v1"), nil
}

func Path(jobKey string) (string, error) {
	if err := validateJobKey(jobKey); err != nil {
		return "", err
	}
	root, err := Root()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, jobKey+".json"), nil
}

func Load(jobKey string) (Record, bool, error) {
	path, err := Path(jobKey)
	if err != nil {
		return Record{}, false, err
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not read job cache at %s", path), err)
	}
	var record Record
	if err := jsondecode.Unmarshal(b, &record); err != nil {
		return Record{}, true, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not parse job cache at %s", path), err)
	}
	return record, true, nil
}

func List() ([]Entry, error) {
	root, err := Root()
	if err != nil {
		return nil, err
	}
	dirEntries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not read job cache directory %s", root), err)
	}

	entries := make([]Entry, 0, len(dirEntries))
	for _, dirEntry := range dirEntries {
		if dirEntry.IsDir() || !strings.HasSuffix(dirEntry.Name(), ".json") {
			continue
		}
		path := filepath.Join(root, dirEntry.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not read job cache at %s", path), err)
		}
		var record Record
		if err := jsondecode.Unmarshal(b, &record); err != nil {
			return nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not parse job cache at %s", path), err)
		}
		entries = append(entries, Entry{Path: path, Record: record})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Record.JobKey < entries[j].Record.JobKey
	})
	return entries, nil
}

func FindCompletedByPath(path string) ([]Entry, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, apperr.New(apperr.CodeInvalidInput, "path cannot be empty")
	}
	target := newComparablePath(path)
	root, err := Root()
	if err != nil {
		return nil, err
	}
	dirEntries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not read job cache directory %s", root), err)
	}

	matches := make([]Entry, 0)
	for _, dirEntry := range dirEntries {
		if dirEntry.IsDir() || !strings.HasSuffix(dirEntry.Name(), ".json") {
			continue
		}
		cachePath := filepath.Join(root, dirEntry.Name())
		b, err := os.ReadFile(cachePath)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not read job cache at %s", cachePath), err)
		}
		var metadata pathRecord
		if err := jsondecode.Unmarshal(b, &metadata); err != nil {
			return nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not parse job cache at %s", cachePath), err)
		}
		if metadata.Status != StatusCompleted || !metadata.matchesPath(target) {
			continue
		}
		var record Record
		if err := jsondecode.Unmarshal(b, &record); err != nil {
			return nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not parse job cache at %s", cachePath), err)
		}
		matches = append(matches, Entry{Path: cachePath, Record: record})
	}
	sort.Slice(matches, func(i, j int) bool {
		return matches[i].Record.JobKey < matches[j].Record.JobKey
	})
	return matches, nil
}

func (r pathRecord) matchesPath(target comparablePath) bool {
	for _, candidate := range []string{r.SourcePath, r.OutputPath, r.RawOutputPath} {
		if newComparablePath(candidate).equals(target) {
			return true
		}
	}
	return false
}

func newComparablePath(path string) comparablePath {
	path = strings.TrimSpace(path)
	if path == "" {
		return comparablePath{}
	}
	comparable := comparablePath{clean: filepath.Clean(path)}
	if canonical, err := canonicalAbs(path); err == nil {
		comparable.canonical = canonical
	}
	return comparable
}

func (p comparablePath) equals(other comparablePath) bool {
	if p.clean == "" || other.clean == "" {
		return false
	}
	return p.clean == other.clean || p.canonical != "" && p.canonical == other.canonical
}

func canonicalAbs(path string) (string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	dir, file := filepath.Split(absPath)
	if realDir, err := filepath.EvalSymlinks(dir); err == nil {
		absPath = filepath.Join(realDir, file)
	}
	return filepath.Clean(absPath), nil
}

func Save(record Record) (string, error) {
	lock, lockPath, err := acquireJobLock(record.JobKey)
	if err != nil {
		return "", err
	}
	path, saveErr := saveRecord(record)
	if err := releaseJobLock(lock, lockPath, saveErr); err != nil {
		return "", err
	}
	return path, nil
}

func Claim(record Record) (string, bool, error) {
	lock, lockPath, err := acquireJobLock(record.JobKey)
	if err != nil {
		return "", false, err
	}
	path, err := Path(record.JobKey)
	claimed := false
	if err == nil {
		var existing Record
		var found bool
		existing, found, err = Load(record.JobKey)
		if err == nil && (!found || existing.Status == StatusFailed) {
			path, err = saveRecord(record)
			claimed = err == nil
		}
	}
	if err := releaseJobLock(lock, lockPath, err); err != nil {
		return "", false, err
	}
	return path, claimed, nil
}

func UpdateIfAttempt(jobKey, attemptID string, update func(*Record) bool) (string, bool, error) {
	if strings.TrimSpace(attemptID) == "" {
		return "", false, apperr.New(apperr.CodeInvalidInput, "attempt ID cannot be empty")
	}
	if update == nil {
		return "", false, apperr.New(apperr.CodeInvalidInput, "attempt update cannot be nil")
	}
	lock, lockPath, err := acquireJobLock(jobKey)
	if err != nil {
		return "", false, err
	}
	path, err := Path(jobKey)
	saved := false
	if err == nil {
		var existing Record
		var found bool
		existing, found, err = Load(jobKey)
		if err == nil && found && existing.AttemptID == attemptID && update(&existing) {
			path, err = saveRecord(existing)
			saved = err == nil
		}
	}
	if err := releaseJobLock(lock, lockPath, err); err != nil {
		return "", false, err
	}
	return path, saved, nil
}

func SaveIfUnchanged(record Record, expectedUpdatedAt time.Time) (string, bool, error) {
	lock, lockPath, err := acquireJobLock(record.JobKey)
	if err != nil {
		return "", false, err
	}
	path, err := Path(record.JobKey)
	saved := false
	if err == nil {
		var existing Record
		var found bool
		existing, found, err = Load(record.JobKey)
		if err == nil && found && existing.UpdatedAt.Equal(expectedUpdatedAt) {
			path, err = saveRecord(record)
			saved = err == nil
		}
	}
	if err := releaseJobLock(lock, lockPath, err); err != nil {
		return "", false, err
	}
	return path, saved, nil
}

func acquireJobLock(jobKey string) (*os.File, string, error) {
	path, err := Path(jobKey)
	if err != nil {
		return nil, "", err
	}
	root := filepath.Dir(path)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not create job cache directory %s", root), err)
	}
	lockPath := filepath.Join(root, "."+jobKey+".lock")
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not open job cache lock %s", lockPath), err)
	}
	if err := lock.Chmod(0o600); err != nil {
		_ = lock.Close()
		return nil, "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not set permissions on %s", lockPath), err)
	}
	if err := lockFile(lock); err != nil {
		_ = lock.Close()
		return nil, "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not lock job cache at %s", lockPath), err)
	}
	return lock, lockPath, nil
}

func releaseJobLock(lock *os.File, lockPath string, operationErr error) error {
	unlockErr := unlockFile(lock)
	closeErr := lock.Close()
	if operationErr != nil {
		return operationErr
	}
	if unlockErr != nil && closeErr != nil {
		return apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not release job cache lock %s (unlock: %v)", lockPath, unlockErr), closeErr)
	}
	return nil
}

func saveRecord(record Record) (string, error) {
	path, tmpPath, err := prepareSave(record)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = os.Remove(tmpPath)
	}()
	if err := os.Rename(tmpPath, path); err != nil {
		return "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not save job cache to %s", path), err)
	}
	return path, nil
}

func prepareSave(record Record) (string, string, error) {
	if err := validateJobKey(record.JobKey); err != nil {
		return "", "", err
	}
	root, err := Root()
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not create job cache directory %s", root), err)
	}
	record.SchemaVersion = SchemaVersion
	now := time.Now().UTC()
	if record.CreatedAt.IsZero() {
		record.CreatedAt = now
	}
	record.UpdatedAt = now
	if record.Status == StatusCompleted && record.CompletedAt == nil {
		completedAt := now
		record.CompletedAt = &completedAt
	}

	b, err := json.Marshal(record)
	if err != nil {
		return "", "", apperr.Wrap(apperr.CodeUnexpected, "could not encode job cache", err)
	}
	b = append(b, '\n')

	path := filepath.Join(root, record.JobKey+".json")
	tmp, err := os.CreateTemp(root, "."+record.JobKey+".*.tmp")
	if err != nil {
		return "", "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not create temp job cache in %s", root), err)
	}
	tmpPath := tmp.Name()
	keepTemp := false
	defer func() {
		if !keepTemp {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not set permissions on %s", tmpPath), err)
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return "", "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not write job cache to %s", tmpPath), err)
	}
	if err := tmp.Close(); err != nil {
		return "", "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not close job cache temp file %s", tmpPath), err)
	}
	keepTemp = true
	return path, tmpPath, nil
}

func validateJobKey(jobKey string) error {
	if jobKey == "" {
		return apperr.New(apperr.CodeInvalidInput, "job key cannot be empty")
	}
	if len(jobKey) > 128 {
		return apperr.New(apperr.CodeInvalidInput, "job key is too long")
	}
	for _, r := range jobKey {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			continue
		}
		return apperr.New(apperr.CodeInvalidInput, "job key may contain only letters, digits, hyphens, and underscores")
	}
	return nil
}

func FileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not open media file %s for hashing", path), err)
	}
	defer file.Close()

	hash, err := ReadSeekerSHA256(file)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not hash media file %s", path), err)
	}
	return hash, nil
}

func ReadSeekerSHA256(reader io.ReadSeeker) (string, error) {
	if _, err := reader.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, reader); err != nil {
		return "", err
	}
	if _, err := reader.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func RequestHash(req RemoteRequest) (string, error) {
	req.Keyterms = normalizedStrings(req.Keyterms)
	return HashJSON(req)
}

func JobKey(baseURL, accountNamespace, audioSHA256, requestHash string) (string, error) {
	return HashJSON(struct {
		Version          string `json:"version"`
		BaseURL          string `json:"base_url"`
		AccountNamespace string `json:"account_namespace"`
		AudioSHA256      string `json:"audio_sha256"`
		RequestHash      string `json:"request_hash"`
	}{
		Version:          PreparedMediaInputContract,
		BaseURL:          strings.TrimRight(baseURL, "/"),
		AccountNamespace: accountNamespace,
		AudioSHA256:      audioSHA256,
		RequestHash:      requestHash,
	})
}

func HashJSON(value any) (string, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeUnexpected, "could not encode hash input", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func UserNamespace(userID string) string {
	return "elevenlabs_user:" + strings.TrimSpace(userID)
}

func APIKeyNamespace(apiKey string) string {
	sum := sha256.Sum256([]byte(apiKey))
	return "api_key_sha256:" + hex.EncodeToString(sum[:])
}

func normalizedStrings(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			out = append(out, value)
		}
	}
	sort.Strings(out)
	return out
}
