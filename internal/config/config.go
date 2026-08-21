package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
	"github.com/emiliopalmerini/podscribe/internal/credentials"
	"github.com/emiliopalmerini/podscribe/internal/filewrite"
)

const (
	CurrentVersion      = 2
	DefaultProfile      = "default"
	ProviderElevenLabs  = "elevenlabs"
	DefaultRegion       = "global"
	DefaultBaseURL      = "https://api.elevenlabs.io"
	EnvElevenLabsAPIKey = "ELEVENLABS_API_KEY"
)

var elevenLabsRegions = map[string]string{
	"global": DefaultBaseURL,
	"eu":     "https://api.eu.residency.elevenlabs.io",
	"india":  "https://api.in.residency.elevenlabs.io",
}

type Profile struct {
	Provider string `json:"provider"`
	Region   string `json:"region,omitempty"`
}

type Config struct {
	Version       int                `json:"version"`
	ActiveProfile string             `json:"active_profile"`
	Profiles      map[string]Profile `json:"profiles"`

	LegacyAPIKey  string `json:"api_key,omitempty"`
	LegacyBaseURL string `json:"base_url,omitempty"`
}

type Runtime struct {
	ProfileName      string
	Provider         string
	Region           string
	BaseURL          string
	Credential       string
	CredentialSource string
	ConfigPath       string
	ConfigFound      bool
}

func Path() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", apperr.Wrap(apperr.CodeConfig, "could not determine home directory", err)
	}
	return filepath.Join(home, ".podscribe", "config.json"), nil
}

func Load() (Config, string, bool, error) {
	path, err := Path()
	if err != nil {
		return Config{}, "", false, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, path, false, nil
	}
	if err != nil {
		return Config{}, path, false, apperr.Wrap(apperr.CodeConfig, fmt.Sprintf("could not read config at %s", path), err)
	}
	var cfg Config
	if err := json.Unmarshal(b, &cfg); err != nil {
		return Config{}, path, true, apperr.Wrap(apperr.CodeConfig, fmt.Sprintf("could not parse config at %s", path), err)
	}
	return cfg, path, true, nil
}

func Save(cfg Config) (string, error) {
	path, err := Path()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not create config directory %s", filepath.Dir(path)), err)
	}
	cfg.Version = CurrentVersion
	cfg.LegacyAPIKey = ""
	cfg.LegacyBaseURL = ""
	if cfg.ActiveProfile == "" {
		cfg.ActiveProfile = DefaultProfile
	}
	if cfg.Profiles == nil {
		cfg.Profiles = map[string]Profile{}
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", apperr.Wrap(apperr.CodeConfig, "could not encode config", err)
	}
	b = append(b, '\n')
	if err := filewrite.WriteAtomic(path, b, 0o600, true); err != nil {
		return "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not write config at %s", path), err)
	}
	return path, nil
}

func Resolve(store credentials.Store, profileOverride string) (Runtime, error) {
	cfg, path, found, err := Load()
	if err != nil {
		return Runtime{}, err
	}
	if found && cfg.Version == 0 {
		cfg, err = migrateLegacy(cfg, store)
		if err != nil {
			return Runtime{}, err
		}
	}
	if !found {
		cfg = defaultConfig()
	}
	if cfg.Version != CurrentVersion {
		return Runtime{}, apperr.New(apperr.CodeConfig, fmt.Sprintf("unsupported config version %d", cfg.Version))
	}

	profileName := strings.TrimSpace(profileOverride)
	if profileName == "" {
		profileName = strings.TrimSpace(cfg.ActiveProfile)
	}
	if profileName == "" {
		profileName = DefaultProfile
	}
	profile, ok := cfg.Profiles[profileName]
	if !ok {
		return Runtime{}, apperr.New(apperr.CodeConfig, fmt.Sprintf("profile %q is not configured", profileName))
	}
	baseURL, envName, err := providerSettings(profile)
	if err != nil {
		return Runtime{}, err
	}
	rt := Runtime{
		ProfileName:      profileName,
		Provider:         strings.TrimSpace(profile.Provider),
		Region:           normalizedRegion(profile.Region),
		BaseURL:          baseURL,
		CredentialSource: "missing",
		ConfigPath:       path,
		ConfigFound:      found,
	}
	if secret := strings.TrimSpace(os.Getenv(envName)); secret != "" {
		rt.Credential = secret
		rt.CredentialSource = "env"
		return rt, nil
	}
	secret, err := store.Get(credentials.Account(rt.Provider, profileName))
	if errors.Is(err, credentials.ErrNotFound) {
		return rt, nil
	}
	if err != nil {
		return Runtime{}, apperr.Wrap(apperr.CodeConfig, "could not access OS keychain", err)
	}
	rt.Credential = strings.TrimSpace(secret)
	if rt.Credential != "" {
		rt.CredentialSource = "keychain"
	}
	return rt, nil
}

func SaveProfile(store credentials.Store, profileName string, profile Profile, secret string) (string, error) {
	profileName = strings.TrimSpace(profileName)
	if profileName == "" {
		profileName = DefaultProfile
	}
	profile.Provider = strings.TrimSpace(profile.Provider)
	profile.Region = normalizedRegion(profile.Region)
	if _, _, err := providerSettings(profile); err != nil {
		return "", err
	}
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return "", apperr.New(apperr.CodeInvalidInput, "API key must not be empty")
	}
	if err := store.Set(credentials.Account(profile.Provider, profileName), secret); err != nil {
		return "", apperr.Wrap(apperr.CodeConfig, "could not store API key in OS keychain", err)
	}
	cfg, _, found, err := Load()
	if err != nil {
		return "", err
	}
	if !found || cfg.Version == 0 {
		cfg = defaultConfig()
	}
	if cfg.Version != CurrentVersion {
		return "", apperr.New(apperr.CodeConfig, fmt.Sprintf("unsupported config version %d", cfg.Version))
	}
	if cfg.Profiles == nil {
		cfg.Profiles = map[string]Profile{}
	}
	cfg.ActiveProfile = profileName
	cfg.Profiles[profileName] = profile
	return Save(cfg)
}

func defaultConfig() Config {
	return Config{
		Version:       CurrentVersion,
		ActiveProfile: DefaultProfile,
		Profiles: map[string]Profile{
			DefaultProfile: {Provider: ProviderElevenLabs, Region: DefaultRegion},
		},
	}
}

func migrateLegacy(legacy Config, store credentials.Store) (Config, error) {
	region, err := regionForLegacyURL(legacy.LegacyBaseURL)
	if err != nil {
		return Config{}, err
	}
	if secret := strings.TrimSpace(legacy.LegacyAPIKey); secret != "" {
		account := credentials.Account(ProviderElevenLabs, DefaultProfile)
		if err := store.Set(account, secret); err != nil {
			return Config{}, apperr.Wrap(apperr.CodeConfig, "could not migrate API key to OS keychain", err)
		}
	}
	cfg := defaultConfig()
	cfg.Profiles[DefaultProfile] = Profile{Provider: ProviderElevenLabs, Region: region}
	if _, err := Save(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func providerSettings(profile Profile) (baseURL, envName string, err error) {
	if strings.TrimSpace(profile.Provider) != ProviderElevenLabs {
		return "", "", apperr.New(apperr.CodeConfig, fmt.Sprintf("unsupported provider %q", profile.Provider))
	}
	region := normalizedRegion(profile.Region)
	baseURL, ok := elevenLabsRegions[region]
	if !ok {
		return "", "", apperr.New(apperr.CodeConfig, fmt.Sprintf("unsupported ElevenLabs region %q", region))
	}
	return baseURL, EnvElevenLabsAPIKey, nil
}

func normalizedRegion(region string) string {
	region = strings.TrimSpace(region)
	if region == "" {
		return DefaultRegion
	}
	return region
}

func regionForLegacyURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return DefaultRegion, nil
	}
	for region, endpoint := range elevenLabsRegions {
		if raw == endpoint {
			return region, nil
		}
	}
	return "", apperr.New(apperr.CodeConfig, "legacy base_url is not an official ElevenLabs endpoint; remove it before migration")
}
