package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emiliopalmerini/podscribe/internal/credentials"
)

type memoryStore struct {
	values map[string]string
	setErr error
}

func (s *memoryStore) Get(account string) (string, error) {
	secret, ok := s.values[account]
	if !ok {
		return "", credentials.ErrNotFound
	}
	return secret, nil
}

func (s *memoryStore) Set(account, secret string) error {
	if s.setErr != nil {
		return s.setErr
	}
	if s.values == nil {
		s.values = map[string]string{}
	}
	s.values[account] = secret
	return nil
}

func (s *memoryStore) Delete(account string) error {
	delete(s.values, account)
	return nil
}

func TestResolveUsesEnvBeforeKeychain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(EnvElevenLabsAPIKey, "env-key")
	store := &memoryStore{values: map[string]string{credentials.Account(ProviderElevenLabs, DefaultProfile): "keychain-key"}}

	rt, err := Resolve(store, "")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if rt.Credential != "env-key" || rt.CredentialSource != "env" {
		t.Fatalf("credential = %q via %q, want env", rt.Credential, rt.CredentialSource)
	}
}

func TestResolveUsesSelectedProfileKeychain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(EnvElevenLabsAPIKey, "")
	store := &memoryStore{values: map[string]string{credentials.Account(ProviderElevenLabs, "eu-work"): "keychain-key"}}
	if _, err := Save(Config{
		ActiveProfile: DefaultProfile,
		Profiles: map[string]Profile{
			DefaultProfile: {Provider: ProviderElevenLabs, Region: DefaultRegion},
			"eu-work":      {Provider: ProviderElevenLabs, Region: "eu"},
		},
	}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	rt, err := Resolve(store, "eu-work")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if rt.ProfileName != "eu-work" || rt.Region != "eu" || rt.BaseURL != elevenLabsRegions["eu"] {
		t.Fatalf("runtime = %+v", rt)
	}
	if rt.Credential != "keychain-key" || rt.CredentialSource != "keychain" {
		t.Fatalf("credential = %q via %q", rt.Credential, rt.CredentialSource)
	}
}

func TestResolveMissingAuthUsesDefaultProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(EnvElevenLabsAPIKey, "")

	rt, err := Resolve(&memoryStore{}, "")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if rt.Credential != "" || rt.CredentialSource != "missing" || rt.Provider != ProviderElevenLabs {
		t.Fatalf("runtime = %+v", rt)
	}
	if rt.ConfigPath != filepath.Join(home, ".podscribe", "config.json") {
		t.Fatalf("config path = %q", rt.ConfigPath)
	}
}

func TestResolveMigratesLegacySecretThenErasesPlaintext(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(EnvElevenLabsAPIKey, "")
	path, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"api_key":"legacy-secret","base_url":"https://api.elevenlabs.io"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	store := &memoryStore{}

	rt, err := Resolve(store, "")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if rt.Credential != "legacy-secret" || rt.CredentialSource != "keychain" {
		t.Fatalf("runtime = %+v", rt)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "legacy-secret") || strings.Contains(string(b), "api_key") {
		t.Fatalf("migrated config still contains credential: %s", b)
	}
}

func TestLegacyMigrationKeepsFileWhenKeychainWriteFails(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := []byte(`{"api_key":"legacy-secret"}`)
	if err := os.WriteFile(path, legacy, 0o600); err != nil {
		t.Fatal(err)
	}

	_, err = Resolve(&memoryStore{setErr: errors.New("unavailable")}, "")
	if err == nil {
		t.Fatal("Resolve() error = nil")
	}
	b, readErr := os.ReadFile(path)
	if readErr != nil || string(b) != string(legacy) {
		t.Fatalf("legacy config changed: %q, %v", b, readErr)
	}
}

func TestSaveWritesPrivateSecretFreeConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path, err := Save(Config{Profiles: map[string]Profile{DefaultProfile: {Provider: ProviderElevenLabs, Region: DefaultRegion}}})
	if err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("config permissions = %o, want 0600", got)
	}
}
