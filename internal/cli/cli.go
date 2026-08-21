package cli

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	sdk "github.com/emiliopalmerini/elevenlabs-go/elevenlabs"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
	"github.com/emiliopalmerini/podscribe/internal/config"
	"github.com/emiliopalmerini/podscribe/internal/credentials"
	elclient "github.com/emiliopalmerini/podscribe/internal/elevenlabs"
	"github.com/emiliopalmerini/podscribe/internal/filewrite"
	"github.com/emiliopalmerini/podscribe/internal/jobstore"
	"github.com/emiliopalmerini/podscribe/internal/jsondecode"
	"github.com/emiliopalmerini/podscribe/internal/locate"
	"github.com/emiliopalmerini/podscribe/internal/output"
	"github.com/emiliopalmerini/podscribe/internal/providers"
	"github.com/emiliopalmerini/podscribe/internal/render"
	"github.com/emiliopalmerini/podscribe/internal/transcription"
)

type rootOptions struct {
	json             bool
	quiet            bool
	profile          string
	version          string
	in               io.Reader
	out              io.Writer
	errOut           io.Writer
	credentialStore  credentials.Store
	endpointOverride string
	readSecret       func(io.Reader, io.Writer) (string, error)
	activeSecrets    []string
}

func (o *rootOptions) diagnosticsEnabled() bool {
	return !o.json && !o.quiet
}

func Execute(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer, version string) error {
	return execute(ctx, args, in, out, errOut, version, credentials.NewKeyring(), "", readSecretTTY)
}

func execute(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer, version string, store credentials.Store, endpointOverride string, readSecret func(io.Reader, io.Writer) (string, error)) error {
	opts := &rootOptions{
		version: version, in: in, out: out, errOut: errOut,
		credentialStore: store, endpointOverride: endpointOverride, readSecret: readSecret,
	}
	if rootBoolFlag(args, "version", "v") && rootBoolFlag(args, "json", "") {
		return output.JSONSuccess(out, map[string]any{"version": version})
	}
	cmd := newRootCommand(ctx, opts)
	cmd.SetArgs(args)
	cmd.SetIn(in)
	cmd.SetOut(out)
	cmd.SetErr(errOut)

	err := normalizeCLIError(cmd.Execute())
	if err == nil {
		return nil
	}
	if opts.json {
		_ = output.JSONErrorWithSecrets(out, err, opts.activeSecrets...)
	} else {
		output.HumanErrorWithSecrets(errOut, err, opts.activeSecrets...)
	}
	return err
}

func normalizeCLIError(err error) error {
	if err == nil || apperr.Code(err) != apperr.CodeUnexpected {
		return err
	}
	message := err.Error()
	for _, prefix := range []string{
		"unknown command ",
		"unknown flag:",
		"unknown shorthand flag:",
		"flag needs an argument:",
		"accepts ",
		"requires ",
		"invalid argument ",
	} {
		if strings.HasPrefix(message, prefix) {
			return apperr.Wrap(apperr.CodeInvalidInput, message, err)
		}
	}
	return err
}

func newRootCommand(ctx context.Context, opts *rootOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:           "podscribe",
		Short:         "Transcribe podcast audio with ElevenLabs",
		Version:       opts.version,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	cmd.SetVersionTemplate("podscribe {{.Version}}\n")
	cmd.PersistentFlags().BoolVar(&opts.json, "json", false, "emit machine-readable JSON on stdout")
	cmd.PersistentFlags().BoolVar(&opts.quiet, "quiet", false, "suppress progress and non-error diagnostics")
	cmd.PersistentFlags().StringVar(&opts.profile, "profile", "", "configuration profile to use")

	cmd.AddCommand(newInitCommand(opts))
	cmd.AddCommand(newLogoutCommand(opts))
	cmd.AddCommand(newDoctorCommand(ctx, opts))
	cmd.AddCommand(newTranscribeCommand(ctx, opts))
	cmd.AddCommand(newSubmitCommand(ctx, opts))
	cmd.AddCommand(newTranscriptsCommand(ctx, opts))
	cmd.AddCommand(newRequestCommand(ctx, opts))
	return cmd
}

func rootBoolFlag(args []string, name, shorthand string) bool {
	longFlag := "--" + name
	longPrefix := longFlag + "="
	shortFlag := ""
	if shorthand != "" {
		shortFlag = "-" + shorthand
	}
	found := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return false
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			return false
		}
		if arg == longFlag || (shortFlag != "" && arg == shortFlag) {
			found = true
			continue
		}
		if after, ok := strings.CutPrefix(arg, longPrefix); ok {
			if after != "true" {
				return false
			}
			found = true
			continue
		}
		switch arg {
		case "--json", "--quiet", "--version", "-v":
			continue
		case "--json=true", "--json=false", "--quiet=true", "--quiet=false", "--version=true", "--version=false":
			continue
		case "--profile":
			i++
			if i >= len(args) {
				return false
			}
		default:
			if strings.HasPrefix(arg, "--profile=") {
				continue
			}
			return false
		}
	}
	return found
}

func newInitCommand(opts *rootOptions) *cobra.Command {
	var provider string
	var region string
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Configure a provider profile and store its credential in the OS keychain",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			secret, err := opts.readSecret(opts.in, opts.errOut)
			if err != nil {
				return err
			}
			profileName := strings.TrimSpace(opts.profile)
			if profileName == "" {
				profileName = config.DefaultProfile
			}
			path, err := config.SaveProfile(opts.credentialStore, profileName, config.Profile{
				Provider: provider,
				Region:   region,
			}, secret)
			if err != nil {
				return err
			}
			data := map[string]any{
				"config_path": path,
				"profile":     profileName,
				"provider":    provider,
				"region":      region,
				"credential":  "stored_in_keychain",
			}
			if opts.json {
				return output.JSONSuccess(opts.out, data)
			}
			fmt.Fprintf(opts.out, "Wrote config to %s\n", path)
			return nil
		},
	}
	cmd.Flags().StringVar(&provider, "provider", config.ProviderElevenLabs, "transcription provider")
	cmd.Flags().StringVar(&region, "region", config.DefaultRegion, "provider data region")
	return cmd
}

func readSecretTTY(in io.Reader, prompt io.Writer) (string, error) {
	file, ok := in.(*os.File)
	if !ok || !term.IsTerminal(int(file.Fd())) {
		return "", apperr.New(apperr.CodeInvalidInput, "init requires a terminal; use ELEVENLABS_API_KEY in headless environments")
	}
	fmt.Fprint(prompt, "ElevenLabs API key: ")
	secret, err := term.ReadPassword(int(file.Fd()))
	fmt.Fprintln(prompt)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInvalidInput, "could not read API key from terminal", err)
	}
	if strings.TrimSpace(string(secret)) == "" {
		return "", apperr.New(apperr.CodeInvalidInput, "API key must not be empty")
	}
	return string(secret), nil
}

func newLogoutCommand(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Delete a profile credential from the OS keychain",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			rt, err := resolveRuntime(opts)
			if err != nil {
				return err
			}
			err = opts.credentialStore.Delete(credentials.Account(rt.Provider, rt.ProfileName))
			if err != nil && !errors.Is(err, credentials.ErrNotFound) {
				return apperr.Wrap(apperr.CodeConfig, "could not delete credential from OS keychain", err)
			}
			data := map[string]any{
				"profile":  rt.ProfileName,
				"provider": rt.Provider,
				"deleted":  err == nil,
			}
			if rt.CredentialSource == "env" {
				data["environment_override"] = config.EnvElevenLabsAPIKey
			}
			if opts.json {
				return output.JSONSuccess(opts.out, data)
			}
			if err == nil {
				fmt.Fprintf(opts.out, "Deleted keychain credential for profile %s\n", rt.ProfileName)
			} else {
				fmt.Fprintf(opts.out, "No keychain credential found for profile %s\n", rt.ProfileName)
			}
			if rt.CredentialSource == "env" {
				fmt.Fprintf(opts.errOut, "Warning: %s remains set.\n", config.EnvElevenLabsAPIKey)
			}
			return nil
		},
	}
}

func resolveRuntime(opts *rootOptions) (config.Runtime, error) {
	rt, err := config.Resolve(opts.credentialStore, opts.profile)
	if err == nil && rt.Credential != "" {
		opts.activeSecrets = append(opts.activeSecrets, rt.Credential)
	}
	if err == nil && opts.endpointOverride != "" {
		rt.BaseURL = opts.endpointOverride
	}
	return rt, err
}

func newDoctorCommand(ctx context.Context, opts *rootOptions) *cobra.Command {
	var strict bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check config, auth, and API reachability",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			rt, err := resolveRuntime(opts)
			if err != nil {
				return err
			}
			data := map[string]any{
				"version":        opts.version,
				"config_path":    rt.ConfigPath,
				"config_found":   rt.ConfigFound,
				"profile":        rt.ProfileName,
				"provider":       rt.Provider,
				"region":         rt.Region,
				"auth_available": rt.Credential != "",
				"auth_source":    rt.CredentialSource,
				"base_url":       rt.BaseURL,
			}
			if rt.Credential == "" {
				if strict {
					return apperr.New(apperr.CodeAuth, "ElevenLabs authentication is not configured")
				}
				data["remote_check"] = "skipped_missing_auth"
				data["setup"] = "Set ELEVENLABS_API_KEY or run podscribe init."
			} else {
				provider, err := providers.New(rt)
				if err != nil {
					return err
				}
				err = provider.Check(ctx)
				if err != nil {
					if strict {
						return err
					}
					data["remote_check"] = "failed"
					data["api_reachable"] = false
					data["api_error"] = output.RedactSecrets(apperr.Message(err), rt.Credential)
				} else {
					data["remote_check"] = "ok"
					data["api_reachable"] = true
				}
			}
			if opts.json {
				return output.JSONSuccess(opts.out, data)
			}
			printDoctor(opts.out, data)
			return nil
		},
	}
	cmd.Flags().BoolVar(&strict, "strict", false, "return nonzero when auth is missing or the remote check fails")
	return cmd
}

func printDoctor(w io.Writer, data map[string]any) {
	fmt.Fprintf(w, "podscribe %v\n", data["version"])
	fmt.Fprintf(w, "Config: %v (found: %v)\n", data["config_path"], data["config_found"])
	fmt.Fprintf(w, "Profile: %v (%v, %v)\n", data["profile"], data["provider"], data["region"])
	fmt.Fprintf(w, "Auth: %v via %v\n", data["auth_available"], data["auth_source"])
	fmt.Fprintf(w, "Base URL: %v\n", data["base_url"])
	fmt.Fprintf(w, "Remote check: %v\n", data["remote_check"])
	if setup, ok := data["setup"]; ok {
		fmt.Fprintf(w, "Setup: %v\n", setup)
	}
	if apiErr, ok := data["api_error"]; ok {
		fmt.Fprintf(w, "API error: %v\n", apiErr)
	}
}

func newTranscribeCommand(ctx context.Context, opts *rootOptions) *cobra.Command {
	var flags transcribeFlags
	cmd := &cobra.Command{
		Use:   "transcribe <media-file|->",
		Short: "Transcribe prepared media to normalized transcript JSON",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return apperr.New(apperr.CodeInvalidInput, "provide exactly one prepared media file or - for stdin")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTranscribe(ctx, opts, flags, args[0], false)
		},
	}
	bindTranscriptionFlags(cmd, &flags, true)
	cmd.Flags().StringVar(&flags.out, "out", "-", "write normalized transcript JSON to this file or - for stdout")
	cmd.Flags().BoolVar(&flags.overwrite, "overwrite", false, "overwrite an existing --out file")
	return cmd
}

func newSubmitCommand(ctx context.Context, opts *rootOptions) *cobra.Command {
	var flags transcribeFlags
	cmd := &cobra.Command{
		Use:   "submit <media-file|->",
		Short: "Submit prepared media to an ElevenLabs webhook",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return apperr.New(apperr.CodeInvalidInput, "provide exactly one prepared media file or - for stdin")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTranscribe(ctx, opts, flags, args[0], true)
		},
	}
	bindTranscriptionFlags(cmd, &flags, false)
	cmd.Flags().StringVar(&flags.webhookID, "webhook-id", "", "specific ElevenLabs webhook ID")
	return cmd
}

func bindTranscriptionFlags(cmd *cobra.Command, flags *transcribeFlags, allowMultiChannel bool) {
	cmd.Flags().StringVar(&flags.model, "model", "scribe_v2", "ElevenLabs speech-to-text model")
	cmd.Flags().StringVar(&flags.language, "language", "", "optional ISO-639 language code")
	cmd.Flags().BoolVar(&flags.diarize, "diarize", false, "annotate speaker turns")
	cmd.Flags().IntVar(&flags.speakers, "speakers", 0, "maximum number of speakers; implies --diarize")
	cmd.Flags().StringArrayVar(&flags.speakerNames, "speaker-name", nil, "speaker display name; repeatable and ordered by detected speaker")
	cmd.Flags().StringVar(&flags.speakerNamesFile, "speaker-names-file", "", "file with one speaker display name per line")
	cmd.Flags().StringArrayVar(&flags.keyterms, "keyterm", nil, "custom vocabulary term; repeatable")
	cmd.Flags().StringVar(&flags.keytermsFile, "keyterms-file", "", "file with one keyterm per line")
	cmd.Flags().StringVar(&flags.inputName, "input-name", "", "filename with extension for media read from stdin")
	cmd.Flags().BoolVar(&flags.clean, "clean", false, "remove fillers and non-speech artifacts where supported")
	cmd.Flags().BoolVar(&flags.noAudioEvents, "no-audio-events", false, "disable audio event tags such as laughter")
	if allowMultiChannel {
		cmd.Flags().BoolVar(&flags.multiChannel, "multi-channel", false, "transcribe prepared multichannel media with combined channel output")
	}
	cmd.Flags().StringVar(&flags.fileFormat, "file-format", "other", "input format: other or pcm_s16le_16")
	cmd.Flags().BoolVar(&flags.retranscribe, "retranscribe", false, "bypass a completed transcript cache and submit a new request")
}

const subtitleFormatBoth = "both"

type transcribeFlags struct {
	model            string
	language         string
	diarize          bool
	speakers         int
	speakerNames     []string
	speakerNamesFile string
	keyterms         []string
	keytermsFile     string
	inputName        string
	clean            bool
	noAudioEvents    bool
	multiChannel     bool
	fileFormat       string
	out              string
	overwrite        bool
	retranscribe     bool
	webhookID        string
}

type transcribeInput struct {
	Path             string
	UploadName       string
	RecordSourcePath string
	SourceLabel      string
	Size             int64
	MediaHash        string
}

func runTranscribe(ctx context.Context, opts *rootOptions, flags transcribeFlags, mediaPath string, submit bool) error {
	if err := validateTranscribeFlags(flags); err != nil {
		return err
	}
	if !submit && opts.json {
		return apperr.New(apperr.CodeInvalidInput, "transcribe writes transcript JSON directly and cannot be used with --json")
	}
	stdinInput := mediaPath == "-"
	if !stdinInput && strings.TrimSpace(flags.inputName) != "" {
		return apperr.New(apperr.CodeInvalidInput, "--input-name requires media input from stdin")
	}
	uploadName := filepath.Base(mediaPath)
	if stdinInput {
		var err error
		uploadName, err = validateStdinInputName(flags.inputName)
		if err != nil {
			return err
		}
	}
	if !submit {
		flags.out = strings.TrimSpace(flags.out)
		if flags.out == "" {
			flags.out = "-"
		}
		if flags.out != "-" {
			if err := ensureWritableTargetWithFlag(flags.out, flags.overwrite, "--overwrite"); err != nil {
				return err
			}
			if !stdinInput {
				if err := validateTranscribePath(mediaPath, flags.out); err != nil {
					return err
				}
			}
		}
	}
	keyterms, err := collectKeyterms(flags.keyterms, flags.keytermsFile)
	if err != nil {
		return err
	}
	if err := validateKeyterms(keyterms); err != nil {
		return err
	}
	speakerNames, err := collectSpeakerNames(flags.speakerNames, flags.speakerNamesFile)
	if err != nil {
		return err
	}
	if err := validateSpeakerNames(speakerNames, flags.speakers); err != nil {
		return err
	}
	speakers := flags.speakers
	diarize := flags.diarize || speakers > 0 || len(speakerNames) > 0
	if speakers == 0 && len(speakerNames) > 0 {
		speakers = len(speakerNames)
	}

	rt, err := resolveRuntime(opts)
	if err != nil {
		return err
	}
	provider, err := providers.New(rt)
	if err != nil {
		return err
	}
	accountNamespace, namespaceSource, err := resolveAccountNamespace(ctx, provider, rt.Credential)
	if err != nil {
		return err
	}
	if namespaceSource == "api_key_hash" && opts.diagnosticsEnabled() {
		fmt.Fprintln(opts.errOut, "Warning: could not resolve ElevenLabs user_id; using API-key hash namespace for cache.")
	}

	var input transcribeInput
	if stdinInput {
		var spoolSize int64
		mediaPath, spoolSize, err = spoolMediaInput(opts.in, uploadName)
		if err == nil {
			defer os.Remove(mediaPath)
			input = transcribeInput{
				Path:        mediaPath,
				UploadName:  uploadName,
				SourceLabel: uploadName,
				Size:        spoolSize,
			}
		}
	} else {
		input, err = resolveTranscribeInput(mediaPath, uploadName)
	}
	if err != nil {
		return err
	}
	transcriptFile, closeTranscriptFile, openedSize, err := elclient.OpenTranscriptFile(input.Path, input.UploadName)
	if err != nil {
		return err
	}
	defer closeTranscriptFile()
	if openedSize == 0 {
		return apperr.New(apperr.CodeInvalidInput, "media file is empty")
	}
	seeker, ok := transcriptFile.Reader.(io.ReadSeeker)
	if !ok {
		return apperr.New(apperr.CodeUnexpected, "prepared media input is not seekable")
	}
	input.Size = openedSize
	input.MediaHash, err = jobstore.ReadSeekerSHA256(seeker)
	if err != nil {
		return apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not hash media file %s", input.SourceLabel), err)
	}

	remoteReq := buildRemoteRequest(flags, keyterms, diarize, speakers, input.UploadName)
	requestHash, err := jobstore.RequestHash(remoteReq)
	if err != nil {
		return err
	}
	jobKey, err := jobstore.JobKey(rt.BaseURL, accountNamespace, input.MediaHash, requestHash)
	if err != nil {
		return err
	}
	cachePath, err := jobstore.Path(jobKey)
	if err != nil {
		return err
	}
	renderReq := buildRenderRequest(input.UploadName, flags, diarize || flags.multiChannel, speakerNames)

	var previousCompleted *jobstore.Record
	cachedRecord, cacheFound, err := jobstore.Load(jobKey)
	if err != nil {
		return err
	}
	if cacheFound && !flags.retranscribe {
		switch cachedRecord.Status {
		case jobstore.StatusCompleted:
			if submit {
				return writeCachedSubmission(opts, cachedRecord, cachePath, accountNamespace, namespaceSource)
			}
			transcript, _, err := transcriptFromRaw(cachedRecord.RawResponse, cachePath)
			if err != nil {
				return err
			}
			raw, err := transcriptJSON(transcript)
			if err != nil {
				return err
			}
			return writeTranscriptJSON(opts, flags, raw, transcribeOutputMeta{
				JobKey:                 jobKey,
				AccountNamespace:       accountNamespace,
				AccountNamespaceSource: namespaceSource,
				CacheStatus:            "hit",
				CachePath:              cachePath,
				ReusedCache:            true,
			})
		case jobstore.StatusPending, jobstore.StatusSubmitted:
			return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("transcription job %s is %s; use --retranscribe to submit a new request or import the webhook result", jobKey, cachedRecord.Status))
		}
	} else if cacheFound && cachedRecord.Status == jobstore.StatusCompleted {
		completed := cachedRecord
		previousCompleted = &completed
	}

	recordRawOutPath := ""
	if !submit && flags.out != "-" {
		recordRawOutPath = flags.out
	}
	record := newJobRecord(jobKey, accountNamespace, rt.BaseURL, input.MediaHash, requestHash, remoteReq, renderReq, input.RecordSourcePath, recordRawOutPath)
	if previousCompleted == nil {
		if !cacheFound || cachedRecord.Status == jobstore.StatusFailed {
			var claimed bool
			cachePath, claimed, err = jobstore.Claim(record)
			if err == nil && !claimed {
				return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("transcription job %s was claimed by another process; retry to use its cached result", jobKey))
			}
		} else {
			var saved bool
			cachePath, saved, err = jobstore.SaveIfUnchanged(record, cachedRecord.UpdatedAt)
			if err == nil && !saved {
				return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("transcription job %s changed while preparing retranscription; retry", jobKey))
			}
		}
		if err != nil {
			return err
		}
	} else {
		active := *previousCompleted
		active.AttemptID = record.AttemptID
		var saved bool
		cachePath, saved, err = jobstore.SaveIfUnchanged(active, previousCompleted.UpdatedAt)
		if err != nil {
			return err
		}
		if !saved {
			return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("transcription job %s changed while preparing retranscription; retry", jobKey))
		}
		previousCompleted = &active
	}

	transcribeReq := buildTranscriptRequest(transcriptFile, flags, keyterms, diarize, speakers)

	if submit {
		transcribeReq.WebhookID = flags.webhookID
		transcribeReq.WebhookMetadata = map[string]any{
			"podscribe_job_key":           jobKey,
			"podscribe_attempt_id":        record.AttemptID,
			"podscribe_account_namespace": accountNamespace,
		}
		return submitWebhookTranscription(ctx, opts, provider, input.SourceLabel, transcribeReq, input.Size, record, previousCompleted, transcribeOutputMeta{
			JobKey:                 jobKey,
			AccountNamespace:       accountNamespace,
			AccountNamespaceSource: namespaceSource,
			CacheStatus:            "submitted",
			CachePath:              cachePath,
			ReusedCache:            false,
		})
	}

	var progress *transcribeProgressPrinter
	if opts.diagnosticsEnabled() {
		fmt.Fprintf(opts.errOut, "Uploading %s (%s) to ElevenLabs...\n", input.SourceLabel, formatBytes(input.Size))
		progress = newTranscribeProgressPrinter(opts.errOut)
	}
	transcribeReq.OnUploadProgress = progressCallback(progress)
	transcript, err := provider.CreateTranscript(ctx, transcribeReq)
	if progress != nil {
		progress.Stop()
	}
	if err != nil {
		if previousCompleted == nil && shouldRecordTranscribeFailure(err) {
			_, _ = saveFailedJob(record, err)
		}
		return err
	}
	raw, err := transcriptJSON(transcript)
	if err != nil {
		return err
	}

	record.Status = jobstore.StatusCompleted
	record.TranscriptionID = transcript.TranscriptionID
	record.RawResponse = append([]byte(nil), raw...)
	record.LastErrorCode = ""
	record.LastErrorMessage = ""
	cachePath, saved, err := jobstore.UpdateIfAttempt(jobKey, record.AttemptID, func(current *jobstore.Record) bool {
		*current = record
		return true
	})
	if err != nil {
		return err
	}
	if !saved {
		return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("transcription job %s changed while saving its completed transcript; cached state was preserved", jobKey))
	}
	return writeTranscriptJSON(opts, flags, raw, transcribeOutputMeta{
		JobKey:                 jobKey,
		AccountNamespace:       accountNamespace,
		AccountNamespaceSource: namespaceSource,
		CacheStatus:            "stored",
		CachePath:              cachePath,
		ReusedCache:            false,
	})
}

type transcribeOutputMeta struct {
	JobKey                 string
	AccountNamespace       string
	AccountNamespaceSource string
	CacheStatus            string
	CachePath              string
	ReusedCache            bool
}

func resolveAccountNamespace(ctx context.Context, provider transcription.Provider, apiKey string) (string, string, error) {
	if strings.TrimSpace(apiKey) == "" {
		return "", "", apperr.New(apperr.CodeAuth, "missing ElevenLabs API key")
	}
	userID, err := provider.UserID(ctx)
	if err == nil {
		return jobstore.UserNamespace(userID), "user", nil
	}
	if code := apperr.Code(err); code == apperr.CodeConfig || code == apperr.CodeAuth {
		return "", "", err
	}
	return jobstore.APIKeyNamespace(apiKey), "api_key_hash", nil
}

func buildTranscriptRequest(file *sdk.File, flags transcribeFlags, keyterms []string, diarize bool, speakers int) sdk.CreateTranscriptRequest {
	req := sdk.CreateTranscriptRequest{
		File:                  file,
		ModelID:               flags.model,
		FileFormat:            flags.fileFormat,
		LanguageCode:          flags.language,
		NumSpeakers:           speakers,
		Keyterms:              append([]string(nil), keyterms...),
		TagAudioEvents:        new(!flags.noAudioEvents),
		TimestampsGranularity: "word",
	}
	if diarize {
		req.Diarize = new(true)
	}
	if flags.clean {
		req.NoVerbatim = new(true)
	}
	if flags.multiChannel {
		req.UseMultiChannel = new(true)
		req.MultichannelOutputStyle = "combined"
	}
	return req
}

func resolveTranscribeInput(mediaPath, uploadName string) (transcribeInput, error) {
	size, err := validateMediaPath(mediaPath)
	if err != nil {
		return transcribeInput{}, err
	}
	return transcribeInput{
		Path:             mediaPath,
		UploadName:       uploadName,
		RecordSourcePath: mediaPath,
		SourceLabel:      mediaPath,
		Size:             size,
	}, nil
}

func buildRemoteRequest(flags transcribeFlags, keyterms []string, diarize bool, speakers int, uploadName string) jobstore.RemoteRequest {
	style := ""
	if flags.multiChannel {
		style = "combined"
	}
	return jobstore.RemoteRequest{
		Model:                   flags.model,
		FileFormat:              flags.fileFormat,
		UploadName:              uploadName,
		Language:                strings.TrimSpace(flags.language),
		Diarize:                 diarize,
		Speakers:                speakers,
		Keyterms:                append([]string(nil), keyterms...),
		Clean:                   flags.clean,
		TagAudioEvents:          !flags.noAudioEvents,
		TimestampsGranularity:   "word",
		UseMultiChannel:         flags.multiChannel,
		MultichannelOutputStyle: style,
	}
}

func buildRenderRequest(uploadName string, flags transcribeFlags, diarize bool, speakerNames []string) jobstore.RenderRequest {
	title := strings.TrimSuffix(uploadName, filepath.Ext(uploadName))
	return jobstore.RenderRequest{
		Title:        title,
		SourceFile:   uploadName,
		Model:        flags.model,
		Diarized:     diarize,
		SpeakerNames: append([]string(nil), speakerNames...),
	}
}

func newJobRecord(jobKey, accountNamespace, baseURL, mediaHash, requestHash string, remoteReq jobstore.RemoteRequest, renderReq jobstore.RenderRequest, sourcePath, rawOutPath string) jobstore.Record {
	now := time.Now().UTC()
	return jobstore.Record{
		SchemaVersion:    jobstore.SchemaVersion,
		JobKey:           jobKey,
		Status:           jobstore.StatusPending,
		AttemptID:        rand.Text(),
		AccountNamespace: accountNamespace,
		BaseURL:          strings.TrimRight(baseURL, "/"),
		AudioSHA256:      mediaHash,
		RequestHash:      requestHash,
		InputContract:    jobstore.PreparedMediaInputContract,
		RemoteRequest:    remoteReq,
		RenderRequest:    renderReq,
		SourcePath:       sourcePath,
		RawOutputPath:    rawOutPath,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
}

func submitWebhookTranscription(ctx context.Context, opts *rootOptions, provider transcription.Provider, uploadLabel string, transcribeReq sdk.CreateTranscriptRequest, mediaSize int64, record jobstore.Record, previousCompleted *jobstore.Record, meta transcribeOutputMeta) error {
	var progress *transcribeProgressPrinter
	if opts.diagnosticsEnabled() {
		fmt.Fprintf(opts.errOut, "Uploading %s (%s) to ElevenLabs webhook...\n", uploadLabel, formatBytes(mediaSize))
		progress = newTranscribeProgressPrinter(opts.errOut)
	}
	transcribeReq.OnUploadProgress = progressCallback(progress)
	response, err := provider.SubmitTranscriptWebhook(ctx, transcribeReq)
	if progress != nil {
		progress.Stop()
	}
	if err != nil {
		if previousCompleted == nil && shouldRecordTranscribeFailure(err) {
			_, _ = saveFailedJob(record, err)
		}
		return err
	}
	if response == nil {
		return apperr.New(apperr.CodeAPI, "ElevenLabs webhook response was empty")
	}

	var updatedRecord jobstore.Record
	cachePath, saved, err := jobstore.UpdateIfAttempt(record.JobKey, record.AttemptID, func(current *jobstore.Record) bool {
		if previousCompleted == nil {
			if current.Status == jobstore.StatusCompleted {
				updatedRecord = *current
				return false
			}
			current.Status = jobstore.StatusSubmitted
			current.WebhookRequestID = response.RequestID
			if response.TranscriptionID != nil {
				current.TranscriptionID = *response.TranscriptionID
			}
		} else {
			current.WebhookRequestID = response.RequestID
		}
		current.LastErrorCode = ""
		current.LastErrorMessage = ""
		updatedRecord = *current
		return true
	})
	if err != nil {
		return err
	}
	if !saved {
		current, found, loadErr := jobstore.Load(record.JobKey)
		if loadErr != nil {
			return loadErr
		}
		if !found || current.Status != jobstore.StatusCompleted || current.AttemptID != record.AttemptID {
			return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("transcription job %s changed while saving submission state; retry", record.JobKey))
		}
		updatedRecord = current
	}
	record = updatedRecord
	meta.CachePath = cachePath

	data := map[string]any{
		"job_key":                  meta.JobKey,
		"attempt_id":               record.AttemptID,
		"account_namespace":        meta.AccountNamespace,
		"account_namespace_source": meta.AccountNamespaceSource,
		"cache_status":             meta.CacheStatus,
		"cache_path":               meta.CachePath,
		"reused_cache":             meta.ReusedCache,
		"webhook_submitted":        true,
		"request_id":               response.RequestID,
		"transcription_id":         optionalStringPtr(response.TranscriptionID),
		"output_path":              optionalString(record.OutputPath),
		"raw_output_path":          optionalString(record.RawOutputPath),
	}
	if opts.json {
		return output.JSONSuccess(opts.out, data)
	}
	fmt.Fprintf(opts.out, "Submitted transcription job %s\n", meta.JobKey)
	if record.TranscriptionID != "" {
		fmt.Fprintf(opts.out, "Transcription ID: %s\n", record.TranscriptionID)
	}
	fmt.Fprintf(opts.out, "Cache: %s\n", meta.CachePath)
	return nil
}

func writeCachedSubmission(opts *rootOptions, record jobstore.Record, cachePath, accountNamespace, namespaceSource string) error {
	data := map[string]any{
		"job_key":                  record.JobKey,
		"account_namespace":        accountNamespace,
		"account_namespace_source": namespaceSource,
		"cache_status":             "hit",
		"cache_path":               cachePath,
		"reused_cache":             true,
		"webhook_submitted":        false,
		"transcription_id":         optionalString(record.TranscriptionID),
	}
	if opts.json {
		return output.JSONSuccess(opts.out, data)
	}
	fmt.Fprintf(opts.out, "Completed transcript already cached for job %s\n", record.JobKey)
	fmt.Fprintf(opts.out, "Cache: %s\n", cachePath)
	return nil
}

func shouldRecordTranscribeFailure(err error) bool {
	switch apperr.Code(err) {
	case apperr.CodeNetwork, apperr.CodeUnexpected:
		return false
	default:
		return true
	}
}

func saveFailedJob(record jobstore.Record, failure error) (string, error) {
	path, _, saveErr := jobstore.UpdateIfAttempt(record.JobKey, record.AttemptID, func(current *jobstore.Record) bool {
		if current.Status != jobstore.StatusPending {
			return false
		}
		current.Status = jobstore.StatusFailed
		current.LastErrorCode = apperr.Code(failure)
		current.LastErrorMessage = output.Redact(apperr.Message(failure))
		return true
	})
	return path, saveErr
}

func transcriptFromRaw(raw []byte, source string) (*sdk.Transcript, []byte, error) {
	if len(raw) == 0 {
		return nil, nil, apperr.New(apperr.CodeFilesystem, fmt.Sprintf("cached transcript at %s is missing raw response; use --retranscribe to submit a new request", source))
	}
	var transcript sdk.Transcript
	if err := jsondecode.Unmarshal(raw, &transcript); err != nil {
		return nil, nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("cached transcript at %s is not valid transcript JSON; use --retranscribe to submit a new request", source), err)
	}
	return &transcript, append([]byte(nil), raw...), nil
}

func transcriptJSON(transcript *sdk.Transcript) ([]byte, error) {
	if transcript == nil {
		return nil, apperr.New(apperr.CodeAPI, "ElevenLabs transcript response was empty")
	}
	raw, err := json.Marshal(transcript)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeAPI, "could not encode transcript JSON", err)
	}
	return raw, nil
}

func writeTranscriptJSON(opts *rootOptions, flags transcribeFlags, raw []byte, meta transcribeOutputMeta) error {
	if opts.diagnosticsEnabled() {
		if meta.ReusedCache {
			fmt.Fprintf(opts.errOut, "Reusing cached ElevenLabs transcript from %s\n", meta.CachePath)
		}
	}
	payload := append(append([]byte(nil), raw...), '\n')
	if flags.out == "-" {
		if _, err := opts.out.Write(payload); err != nil {
			return apperr.Wrap(apperr.CodeFilesystem, "could not write transcript JSON to stdout", err)
		}
		return nil
	}
	if err := filewrite.WriteAtomic(flags.out, payload, 0o644, flags.overwrite); err != nil {
		return apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not write transcript JSON to %s", flags.out), err)
	}
	if opts.diagnosticsEnabled() {
		fmt.Fprintf(opts.errOut, "Wrote %s\n", flags.out)
	}
	return nil
}

func markdownOptionsFromRenderRequest(req jobstore.RenderRequest) render.MarkdownOptions {
	return render.MarkdownOptions{
		Title:        req.Title,
		SourceFile:   req.SourceFile,
		Model:        req.Model,
		GeneratedAt:  time.Now().UTC(),
		Diarized:     req.Diarized,
		Timestamps:   req.Timestamps,
		SpeakerNames: append([]string(nil), req.SpeakerNames...),
	}
}

type subtitleTarget struct {
	Format render.SubtitleFormat
	Path   string
}

type subtitleOutputMeta struct {
	Format        string   `json:"format"`
	OutputPath    string   `json:"output_path"`
	CueCount      int      `json:"cue_count"`
	SpeakerLabels []string `json:"speaker_labels"`
}

func subtitleOptionsFromRenderRequest(req jobstore.RenderRequest, hideSpeakerLabels bool) render.SubtitleOptions {
	return render.SubtitleOptions{
		SpeakerNames:      append([]string(nil), req.SpeakerNames...),
		HideSpeakerLabels: hideSpeakerLabels,
	}
}

func validateSubtitleOutputFlags(format, outPath, outDir string) error {
	formats, err := parseSubtitleFormats(format)
	if err != nil {
		return err
	}
	if strings.TrimSpace(outPath) != "" && strings.TrimSpace(outDir) != "" {
		return apperr.New(apperr.CodeInvalidInput, "subtitle output path and subtitle output directory cannot both be set")
	}
	if strings.TrimSpace(outPath) != "" && len(formats) != 1 {
		return apperr.New(apperr.CodeInvalidInput, "subtitle output path requires a single subtitle format")
	}
	return nil
}

func resolveSubtitleTargets(format, outPath, outDir, basePath string) ([]subtitleTarget, error) {
	if err := validateSubtitleOutputFlags(format, outPath, outDir); err != nil {
		return nil, err
	}
	formats, err := parseSubtitleFormats(format)
	if err != nil {
		return nil, err
	}
	outPath = strings.TrimSpace(outPath)
	outDir = strings.TrimSpace(outDir)
	if outDir != "" {
		if err := validateOutputDir(outDir); err != nil {
			return nil, err
		}
	}

	targets := make([]subtitleTarget, 0, len(formats))
	if outPath != "" {
		targets = append(targets, subtitleTarget{Format: formats[0], Path: outPath})
		return targets, nil
	}

	basePath = strings.TrimSpace(basePath)
	if basePath == "" {
		return nil, apperr.New(apperr.CodeInvalidInput, "subtitle output path cannot be inferred")
	}
	dir := outDir
	if dir == "" {
		dir = filepath.Dir(basePath)
	}
	stem := subtitleOutputStem(basePath)
	for _, format := range formats {
		targets = append(targets, subtitleTarget{
			Format: format,
			Path:   filepath.Join(dir, stem+"."+string(format)),
		})
	}
	return targets, nil
}

func parseSubtitleFormats(format string) ([]render.SubtitleFormat, error) {
	switch normalizeSubtitleFormat(format) {
	case "srt":
		return []render.SubtitleFormat{render.SubtitleFormatSRT}, nil
	case "vtt":
		return []render.SubtitleFormat{render.SubtitleFormatVTT}, nil
	case subtitleFormatBoth:
		return []render.SubtitleFormat{render.SubtitleFormatSRT, render.SubtitleFormatVTT}, nil
	default:
		return nil, apperr.New(apperr.CodeInvalidInput, "subtitle format must be srt, vtt, or both")
	}
}

func normalizeSubtitleFormat(format string) string {
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		return subtitleFormatBoth
	}
	return format
}

func validateOutputDir(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not inspect subtitle output directory %s", path), err)
	}
	if !info.IsDir() {
		return apperr.New(apperr.CodeInvalidInput, "subtitle output directory must be a directory")
	}
	return nil
}

func subtitleOutputStem(path string) string {
	base := filepath.Base(path)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	stem = strings.TrimSuffix(stem, ".transcript")
	if stem == "" || stem == "." {
		return "subtitles"
	}
	return stem
}

func ensureWritableSubtitleTargets(targets []subtitleTarget, force bool) error {
	return ensureWritableSubtitleTargetsWithFlag(targets, force, "--force")
}

func ensureWritableSubtitleTargetsWithFlag(targets []subtitleTarget, overwrite bool, flag string) error {
	for _, target := range targets {
		if err := ensureWritableTargetWithFlag(target.Path, overwrite, flag); err != nil {
			return err
		}
	}
	return nil
}

func writeSubtitleFiles(transcript *sdk.Transcript, targets []subtitleTarget, opts render.SubtitleOptions, force bool) ([]subtitleOutputMeta, error) {
	if err := ensureWritableSubtitleTargets(targets, force); err != nil {
		return nil, err
	}
	outputs := make([]subtitleOutputMeta, 0, len(targets))
	for _, target := range targets {
		result, err := render.Subtitle(transcript, target.Format, opts)
		if err != nil {
			return nil, err
		}
		if err := filewrite.WriteAtomic(target.Path, []byte(result.Content), 0o644, force); err != nil {
			return nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not write subtitle file to %s", target.Path), err)
		}
		speakerLabels := append([]string(nil), result.SpeakerLabels...)
		if speakerLabels == nil {
			speakerLabels = []string{}
		}
		outputs = append(outputs, subtitleOutputMeta{
			Format:        string(target.Format),
			OutputPath:    target.Path,
			CueCount:      len(result.Cues),
			SpeakerLabels: speakerLabels,
		})
	}
	return outputs, nil
}

func writeSubtitleHuman(w io.Writer, outputs []subtitleOutputMeta) {
	for _, out := range outputs {
		fmt.Fprintf(w, "Wrote %s\n", out.OutputPath)
	}
}

func newTranscriptsCommand(ctx context.Context, opts *rootOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "transcripts",
		Short: "Read or delete stored ElevenLabs transcripts",
	}
	cmd.AddCommand(newTranscriptGetCommand(ctx, opts))
	cmd.AddCommand(newTranscriptDeleteCommand(ctx, opts))
	cmd.AddCommand(newTranscriptRenderCommand(opts))
	cmd.AddCommand(newTranscriptLocateCommand(ctx, opts))
	cmd.AddCommand(newTranscriptImportWebhookCommand(opts))
	cmd.AddCommand(newTranscriptSubtitlesCommand(opts))
	return cmd
}

func newTranscriptRenderCommand(opts *rootOptions) *cobra.Command {
	var format string
	var title string
	var sourceFile string
	var model string
	var diarize bool
	var timestamps bool
	var speakerNames []string
	var speakerNamesFile string
	var noSpeakerLabels bool
	cmd := &cobra.Command{
		Use:   "render [transcript-json-file|-]",
		Short: "Render transcript JSON to stdout",
		Args:  renderInputArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateRenderMode(opts); err != nil {
				return err
			}
			transcript, inputPath, err := readTranscriptInput(opts.in, args)
			if err != nil {
				return err
			}
			names, err := collectSpeakerNames(speakerNames, speakerNamesFile)
			if err != nil {
				return err
			}
			switch strings.ToLower(strings.TrimSpace(format)) {
			case "markdown":
				if strings.TrimSpace(sourceFile) == "" && inputPath != "" {
					sourceFile = filepath.Base(inputPath)
				}
				content := render.Markdown(transcript, render.MarkdownOptions{
					Title:        strings.TrimSpace(title),
					SourceFile:   strings.TrimSpace(sourceFile),
					Model:        strings.TrimSpace(model),
					Diarized:     diarize || len(names) > 0,
					Timestamps:   timestamps,
					SpeakerNames: names,
				})
				return writeFilterOutput(opts.out, content)
			case "srt", "vtt":
				result, err := render.Subtitle(transcript, render.SubtitleFormat(strings.ToLower(strings.TrimSpace(format))), render.SubtitleOptions{
					SpeakerNames:      names,
					HideSpeakerLabels: noSpeakerLabels,
				})
				if err != nil {
					return err
				}
				return writeFilterOutput(opts.out, result.Content)
			default:
				return apperr.New(apperr.CodeInvalidInput, "--format must be markdown, srt, or vtt")
			}
		},
	}
	cmd.Flags().StringVar(&format, "format", "markdown", "output format: markdown, srt, or vtt")
	cmd.Flags().StringVar(&title, "title", "", "Markdown title; defaults to the source filename")
	cmd.Flags().StringVar(&sourceFile, "source-file", "", "source filename for Markdown front matter")
	cmd.Flags().StringVar(&model, "model", "", "model name for Markdown front matter")
	cmd.Flags().BoolVar(&diarize, "diarize", false, "render speaker labels when present")
	cmd.Flags().BoolVar(&timestamps, "timestamps", false, "include timestamps in Markdown transcript blocks")
	cmd.Flags().StringArrayVar(&speakerNames, "speaker-name", nil, "speaker display name; repeatable and ordered by detected speaker")
	cmd.Flags().StringVar(&speakerNamesFile, "speaker-names-file", "", "file with one speaker display name per line")
	cmd.Flags().BoolVar(&noSpeakerLabels, "no-speaker-labels", false, "split subtitles on speaker changes without labels")
	return cmd
}

func renderInputArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 1 {
		return apperr.New(apperr.CodeInvalidInput, "provide at most one transcript JSON file or - for stdin")
	}
	return nil
}

func validateRenderMode(opts *rootOptions) error {
	if opts.json {
		return apperr.New(apperr.CodeInvalidInput, "render commands write content directly to stdout and cannot be used with --json")
	}
	return nil
}

func readTranscriptInput(in io.Reader, args []string) (*sdk.Transcript, string, error) {
	reader := in
	inputPath := ""
	var closeInput func() error
	if len(args) == 1 && args[0] != "-" {
		path := strings.TrimSpace(args[0])
		file, err := os.Open(path)
		if err != nil {
			return nil, "", apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not read transcript JSON from %s", path), err)
		}
		reader = file
		inputPath = path
		closeInput = file.Close
	}
	if closeInput != nil {
		defer closeInput()
	}

	var transcript sdk.Transcript
	decoder := jsondecode.NewDecoder(reader)
	if err := decoder.Decode(&transcript); err != nil {
		return nil, "", apperr.Wrap(apperr.CodeInvalidInput, "transcript input is not valid JSON", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, "", apperr.New(apperr.CodeInvalidInput, "transcript input must contain one JSON value")
		}
		return nil, "", apperr.Wrap(apperr.CodeInvalidInput, "transcript input contains invalid trailing data", err)
	}
	return &transcript, inputPath, nil
}

func writeFilterOutput(w io.Writer, content string) error {
	if _, err := io.WriteString(w, content); err != nil {
		return apperr.Wrap(apperr.CodeFilesystem, "could not write rendered transcript to stdout", err)
	}
	return nil
}

func newTranscriptGetCommand(ctx context.Context, opts *rootOptions) *cobra.Command {
	var outPath string
	var overwrite bool
	cmd := &cobra.Command{
		Use:   "get <transcription-id>",
		Short: "Fetch a stored transcript by ID",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return apperr.New(apperr.CodeInvalidInput, "provide a transcription ID")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			stdoutOutput := strings.TrimSpace(outPath) == "-"
			if stdoutOutput && opts.json {
				return apperr.New(apperr.CodeInvalidInput, "--out - writes transcript content directly to stdout and cannot be used with --json")
			}
			if outPath != "" && !stdoutOutput {
				if err := ensureWritableTargetWithFlag(outPath, overwrite, "--overwrite"); err != nil {
					return err
				}
			}
			rt, err := resolveRuntime(opts)
			if err != nil {
				return err
			}
			provider, err := providers.New(rt)
			if err != nil {
				return err
			}
			transcript, err := provider.GetTranscript(ctx, args[0])
			if err != nil {
				return err
			}
			raw, err := transcriptJSON(transcript)
			if err != nil {
				return err
			}
			if outPath != "" && !stdoutOutput {
				if err := filewrite.WriteAtomic(outPath, append(raw, '\n'), 0o644, overwrite); err != nil {
					return apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not write transcript JSON to %s", outPath), err)
				}
			}
			if opts.json {
				data := map[string]any{
					"transcription_id": args[0],
					"output_path":      optionalString(outPath),
					"transcript":       transcript,
				}
				return output.JSONSuccess(opts.out, data)
			}
			if outPath != "" && !stdoutOutput {
				fmt.Fprintf(opts.out, "Wrote %s\n", outPath)
				return nil
			}
			_, err = opts.out.Write(append(raw, '\n'))
			return err
		},
	}
	cmd.Flags().StringVar(&outPath, "out", "", "write normalized transcript JSON to this path or - for stdout")
	cmd.Flags().BoolVar(&overwrite, "overwrite", false, "overwrite an existing output file")
	return cmd
}

func newTranscriptDeleteCommand(ctx context.Context, opts *rootOptions) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "delete <transcription-id>",
		Short: "Delete a stored transcript by ID",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return apperr.New(apperr.CodeInvalidInput, "provide a transcription ID")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return apperr.New(apperr.CodeInvalidInput, "deleting a transcript requires --yes")
			}
			rt, err := resolveRuntime(opts)
			if err != nil {
				return err
			}
			provider, err := providers.New(rt)
			if err != nil {
				return err
			}
			if err := provider.DeleteTranscript(ctx, args[0]); err != nil {
				return err
			}
			data := map[string]any{
				"transcription_id": args[0],
				"deleted":          true,
			}
			if opts.json {
				return output.JSONSuccess(opts.out, data)
			}
			fmt.Fprintf(opts.out, "Deleted transcript %s\n", args[0])
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm deletion")
	return cmd
}

func newTranscriptSubtitlesCommand(opts *rootOptions) *cobra.Command {
	var format string
	var outPath string
	var outDir string
	var jobKey string
	var force bool
	var noSpeakerLabels bool
	cmd := &cobra.Command{
		Use:   "subtitles <source-or-transcript-file>",
		Short: "Render SRT or WebVTT subtitles from a cached transcript",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return apperr.New(apperr.CodeInvalidInput, "provide a source or transcript path")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			entry, err := resolveLocateRecord(args[0], jobKey)
			if err != nil {
				return err
			}
			transcript, _, err := transcriptFromRaw(entry.Record.RawResponse, entry.Path)
			if err != nil {
				return err
			}
			basePath := subtitleBasePath(entry.Record, args[0])
			targets, err := resolveSubtitleTargets(format, outPath, outDir, basePath)
			if err != nil {
				return err
			}
			renderReq := entry.Record.RenderRequest
			if renderReq.Model == "" {
				renderReq.Model = entry.Record.RemoteRequest.Model
			}
			subtitleOutputs, err := writeSubtitleFiles(transcript, targets, subtitleOptionsFromRenderRequest(renderReq, noSpeakerLabels), force)
			if err != nil {
				return err
			}

			data := map[string]any{
				"job_key":          entry.Record.JobKey,
				"cache_path":       entry.Path,
				"source_path":      optionalString(entry.Record.SourcePath),
				"output_path":      optionalString(entry.Record.OutputPath),
				"raw_output_path":  optionalString(entry.Record.RawOutputPath),
				"subtitle_outputs": subtitleOutputs,
			}
			if opts.json {
				return output.JSONSuccess(opts.out, data)
			}
			writeSubtitleHuman(opts.out, subtitleOutputs)
			return nil
		},
	}
	cmd.Flags().StringVar(&format, "format", subtitleFormatBoth, "subtitle format: srt, vtt, or both")
	cmd.Flags().StringVar(&outPath, "out", "", "write one subtitle file to this path; requires --format srt or vtt")
	cmd.Flags().StringVar(&outDir, "out-dir", "", "directory for generated subtitle sidecar files")
	cmd.Flags().StringVar(&jobKey, "job-key", "", "explicit local job key when path matching is ambiguous")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite existing subtitle files")
	cmd.Flags().BoolVar(&noSpeakerLabels, "no-speaker-labels", false, "split on speaker changes without rendering speaker labels")
	return cmd
}

func subtitleBasePath(record jobstore.Record, fallback string) string {
	return firstNonEmptyString(record.SourcePath, record.OutputPath, record.RawOutputPath, fallback)
}

func newTranscriptLocateCommand(_ context.Context, opts *rootOptions) *cobra.Command {
	var text string
	var jobKey string
	var limit int
	cmd := &cobra.Command{
		Use:   "locate [source-or-transcript-file]",
		Short: "Find source timestamps for selected transcript text",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 || len(args) == 1 && strings.TrimSpace(args[0]) == "" {
				return apperr.New(apperr.CodeInvalidInput, "provide at most one source or transcript path")
			}
			if len(args) == 0 && strings.TrimSpace(jobKey) == "" {
				return apperr.New(apperr.CodeInvalidInput, "provide a source or transcript path, or pass --job-key")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit <= 0 {
				return apperr.New(apperr.CodeInvalidInput, "--limit must be greater than 0")
			}
			query, err := readLocateText(opts.in, text)
			if err != nil {
				return err
			}
			path := ""
			if len(args) == 1 {
				path = args[0]
			}
			entry, err := resolveLocateRecord(path, jobKey)
			if err != nil {
				return err
			}
			transcript, _, err := transcriptFromRaw(entry.Record.RawResponse, entry.Path)
			if err != nil {
				return err
			}
			result := locate.Find(transcript, query, limit)
			if !result.HasTimedWords {
				return apperr.New(apperr.CodeNotFound, fmt.Sprintf("cached transcript for job %s does not include word-level timing", entry.Record.JobKey))
			}
			if len(result.Matches) == 0 {
				return apperr.New(apperr.CodeNotFound, "could not locate selected text in cached transcript")
			}
			data := map[string]any{
				"job_key":         entry.Record.JobKey,
				"cache_path":      entry.Path,
				"source_path":     optionalString(entry.Record.SourcePath),
				"output_path":     optionalString(entry.Record.OutputPath),
				"raw_output_path": optionalString(entry.Record.RawOutputPath),
				"query":           query,
				"matches":         result.Matches,
			}
			if opts.json {
				return output.JSONSuccess(opts.out, data)
			}
			writeLocateHuman(opts.out, entry.Record, result.Matches)
			return nil
		},
	}
	cmd.Flags().StringVar(&text, "text", "", "selected transcript text to locate; use - to read stdin")
	cmd.Flags().StringVar(&jobKey, "job-key", "", "explicit local job key when path matching is ambiguous")
	cmd.Flags().IntVar(&limit, "limit", locate.DefaultLimit, "maximum number of matches to return")
	return cmd
}

func readLocateText(in io.Reader, text string) (string, error) {
	if strings.TrimSpace(text) == "" {
		return "", apperr.New(apperr.CodeInvalidInput, "provide --text with selected transcript text or --text - to read stdin")
	}
	if text == "-" {
		b, err := io.ReadAll(in)
		if err != nil {
			return "", apperr.Wrap(apperr.CodeFilesystem, "could not read selected transcript text from stdin", err)
		}
		text = string(b)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", apperr.New(apperr.CodeInvalidInput, "selected transcript text cannot be empty")
	}
	return text, nil
}

func resolveLocateRecord(path, jobKey string) (jobstore.Entry, error) {
	jobKey = strings.TrimSpace(jobKey)
	if jobKey != "" {
		record, found, err := jobstore.Load(jobKey)
		if err != nil {
			return jobstore.Entry{}, err
		}
		if !found {
			return jobstore.Entry{}, apperr.New(apperr.CodeNotFound, fmt.Sprintf("no local job cache found for job %s", jobKey))
		}
		cachePath, err := jobstore.Path(jobKey)
		if err != nil {
			return jobstore.Entry{}, err
		}
		if record.Status != jobstore.StatusCompleted {
			return jobstore.Entry{}, apperr.New(apperr.CodeNotFound, fmt.Sprintf("job %s is %s, not completed", jobKey, record.Status))
		}
		return jobstore.Entry{Path: cachePath, Record: record}, nil
	}

	matches, err := jobstore.FindCompletedByPath(path)
	if err != nil {
		return jobstore.Entry{}, err
	}
	if len(matches) == 0 {
		return jobstore.Entry{}, apperr.New(apperr.CodeNotFound, fmt.Sprintf("no completed cached transcript found for %s; run transcribe first or pass --job-key", path))
	}
	if len(matches) > 1 {
		keys := make([]string, 0, len(matches))
		for _, match := range matches {
			keys = append(keys, match.Record.JobKey)
		}
		return jobstore.Entry{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("%s matches multiple completed jobs (%s); pass --job-key", path, strings.Join(keys, ", ")))
	}
	return matches[0], nil
}

func writeLocateHuman(w io.Writer, record jobstore.Record, matches []locate.Match) {
	sourcePath := firstNonEmptyString(record.SourcePath, record.OutputPath, record.RawOutputPath, record.RenderRequest.SourceFile)
	if len(matches) == 1 {
		match := matches[0]
		fmt.Fprintf(w, "Timestamp: %s (%.3fs)\n", match.Timestamp, match.StartSeconds)
		fmt.Fprintf(w, "Source: %s\n", sourcePath)
		fmt.Fprintf(w, "Match: %s\n", match.Text)
		if match.Context != "" {
			fmt.Fprintf(w, "Context: %s\n", match.Context)
		}
		return
	}

	fmt.Fprintf(w, "Source: %s\n", sourcePath)
	fmt.Fprintf(w, "Matches: %d\n", len(matches))
	for i, match := range matches {
		fmt.Fprintf(w, "%d. %s (%.3fs) %s\n", i+1, match.Timestamp, match.StartSeconds, match.Text)
		if match.Context != "" {
			fmt.Fprintf(w, "   Context: %s\n", match.Context)
		}
	}
}

func newTranscriptImportWebhookCommand(opts *rootOptions) *cobra.Command {
	var outPath string
	var rawOutPath string
	var force bool
	cmd := &cobra.Command{
		Use:   "import-webhook <file|->",
		Short: "Import an ElevenLabs speech-to-text webhook payload into the local job cache",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return apperr.New(apperr.CodeInvalidInput, "provide a webhook payload file or - for stdin")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			payload, err := readPayloadArg(opts.in, args[0])
			if err != nil {
				return err
			}
			jobKey, attemptID, transcriptRaw, err := parseWebhookPayload(payload)
			if err != nil {
				return err
			}
			record, found, err := jobstore.Load(jobKey)
			if err != nil {
				return err
			}
			if !found {
				return apperr.New(apperr.CodeNotFound, fmt.Sprintf("no local job cache found for webhook job %s", jobKey))
			}
			if record.AttemptID != "" && attemptID != record.AttemptID {
				return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("webhook attempt does not match the active attempt for job %s", jobKey))
			}
			cachePath, err := jobstore.Path(jobKey)
			if err != nil {
				return err
			}
			transcript, raw, err := transcriptFromRaw(transcriptRaw, "webhook payload")
			if err != nil {
				return err
			}

			targetOut := outPath
			targetRawOut := rawOutPath
			if record.InputContract == "" {
				targetOut = firstNonEmptyString(targetOut, record.OutputPath)
				targetRawOut = firstNonEmptyString(targetRawOut, record.RawOutputPath)
			}
			if err := ensureWritableTarget(targetOut, force); err != nil {
				return err
			}
			if err := ensureWritableTarget(targetRawOut, force); err != nil {
				return err
			}

			if record.AttemptID == "" {
				record.Status = jobstore.StatusCompleted
				record.RawResponse = append([]byte(nil), raw...)
				if transcript.TranscriptionID != "" {
					record.TranscriptionID = transcript.TranscriptionID
				}
				record.LastErrorCode = ""
				record.LastErrorMessage = ""
				var saved bool
				cachePath, saved, err = jobstore.SaveIfUnchanged(record, record.UpdatedAt)
				if err != nil {
					return err
				}
				if !saved {
					return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("webhook job %s changed while importing; cached state was preserved", jobKey))
				}
			} else {
				var updated jobstore.Record
				var saved bool
				cachePath, saved, err = jobstore.UpdateIfAttempt(jobKey, attemptID, func(current *jobstore.Record) bool {
					current.Status = jobstore.StatusCompleted
					current.RawResponse = append([]byte(nil), raw...)
					if transcript.TranscriptionID != "" {
						current.TranscriptionID = transcript.TranscriptionID
					}
					current.LastErrorCode = ""
					current.LastErrorMessage = ""
					updated = *current
					return true
				})
				if err != nil {
					return err
				}
				if !saved {
					return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("webhook attempt is no longer active for job %s", jobKey))
				}
				record = updated
			}

			if targetOut != "" {
				renderReq := record.RenderRequest
				if renderReq.Model == "" {
					renderReq.Model = record.RemoteRequest.Model
				}
				md := render.Markdown(transcript, markdownOptionsFromRenderRequest(renderReq))
				if err := filewrite.WriteAtomic(targetOut, []byte(md), 0o644, force); err != nil {
					return apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not write transcript to %s", targetOut), err)
				}
			}
			if targetRawOut != "" {
				rawWithNewline := append(append([]byte(nil), raw...), '\n')
				if err := filewrite.WriteAtomic(targetRawOut, rawWithNewline, 0o644, force); err != nil {
					return apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not write raw transcript to %s", targetRawOut), err)
				}
			}

			data := map[string]any{
				"job_key":          jobKey,
				"cache_path":       cachePath,
				"cache_status":     jobstore.StatusCompleted,
				"output_path":      optionalString(targetOut),
				"raw_output_path":  optionalString(targetRawOut),
				"transcription_id": record.TranscriptionID,
			}
			if opts.json {
				return output.JSONSuccess(opts.out, data)
			}
			fmt.Fprintf(opts.out, "Imported webhook transcript for job %s\n", jobKey)
			if targetOut != "" {
				fmt.Fprintf(opts.out, "Wrote %s\n", targetOut)
			}
			if targetRawOut != "" {
				fmt.Fprintf(opts.out, "Wrote %s\n", targetRawOut)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&outPath, "out", "", "write Markdown transcript to this path")
	cmd.Flags().StringVar(&rawOutPath, "raw-out", "", "write normalized transcript JSON to this path")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite existing output files")
	return cmd
}

func newRequestCommand(ctx context.Context, opts *rootOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "request",
		Short: "Raw read-only ElevenLabs API requests",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "get <path>",
		Short: "Run a raw GET request against a /v1/... path",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return apperr.New(apperr.CodeInvalidInput, "provide a /v1/... path")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			rt, err := resolveRuntime(opts)
			if err != nil {
				return err
			}
			provider, err := providers.New(rt)
			if err != nil {
				return err
			}
			rawGetter, ok := provider.(transcription.RawGetter)
			if !ok {
				return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("provider %q does not support raw requests", rt.Provider))
			}
			raw, err := rawGetter.RawGet(ctx, args[0])
			if err != nil {
				return err
			}
			raw, responseIsJSON := output.SanitizeResponse(raw, rt.Credential)
			if opts.json {
				var body any
				if !responseIsJSON || jsondecode.Unmarshal(raw, &body) != nil {
					body = string(raw)
				}
				return output.JSONSuccess(opts.out, body)
			}
			_, err = opts.out.Write(append(raw, '\n'))
			return err
		},
	})
	return cmd
}

func validateMediaPath(path string) (int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not read media file %s", path), err)
	}
	if info.IsDir() {
		return 0, apperr.New(apperr.CodeInvalidInput, "media path must be a file")
	}
	if info.Size() == 0 {
		return 0, apperr.New(apperr.CodeInvalidInput, "media file is empty")
	}
	return info.Size(), nil
}

func validateTranscribeFlags(flags transcribeFlags) error {
	switch flags.model {
	case "scribe_v2", "scribe_v1":
	default:
		return apperr.New(apperr.CodeInvalidInput, "--model must be scribe_v2 or scribe_v1")
	}
	if flags.speakers < 0 || flags.speakers > 32 {
		return apperr.New(apperr.CodeInvalidInput, "--speakers must be between 1 and 32")
	}
	if flags.clean && flags.model != "scribe_v2" {
		return apperr.New(apperr.CodeInvalidInput, "--clean is only supported with scribe_v2")
	}
	switch flags.fileFormat {
	case "other", "pcm_s16le_16":
	default:
		return apperr.New(apperr.CodeInvalidInput, "--file-format must be other or pcm_s16le_16")
	}
	if flags.multiChannel && (flags.diarize || flags.speakers > 0 || len(flags.speakerNames) > 0 || strings.TrimSpace(flags.speakerNamesFile) != "") {
		return apperr.New(apperr.CodeInvalidInput, "--multi-channel cannot be combined with diarization or speaker-name options")
	}
	return nil
}

func validateStdinInputName(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", apperr.New(apperr.CodeInvalidInput, "media input from stdin requires --input-name with a filename and extension")
	}
	if value == "." || value == ".." || strings.ContainsAny(value, `/\`) || filepath.Base(value) != value {
		return "", apperr.New(apperr.CodeInvalidInput, "--input-name must be a filename without directory components")
	}
	if filepath.Ext(value) == "" {
		return "", apperr.New(apperr.CodeInvalidInput, "--input-name must include a file extension")
	}
	return value, nil
}

func spoolMediaInput(in io.Reader, inputName string) (string, int64, error) {
	tmp, err := os.CreateTemp("", "podscribe-stdin-*"+filepath.Ext(inputName))
	if err != nil {
		return "", 0, apperr.Wrap(apperr.CodeFilesystem, "could not create temporary file for media input", err)
	}
	path := tmp.Name()
	remove := true
	defer func() {
		if remove {
			_ = os.Remove(path)
		}
	}()
	size, err := io.Copy(tmp, in)
	if err != nil {
		_ = tmp.Close()
		return "", 0, apperr.Wrap(apperr.CodeFilesystem, "could not spool media input from stdin", err)
	}
	if err := tmp.Close(); err != nil {
		return "", 0, apperr.Wrap(apperr.CodeFilesystem, "could not close temporary media input", err)
	}
	if size == 0 {
		return "", 0, apperr.New(apperr.CodeInvalidInput, "media input from stdin is empty")
	}
	remove = false
	return path, size, nil
}

func collectKeyterms(flagTerms []string, filePath string) ([]string, error) {
	terms := append([]string{}, flagTerms...)
	if filePath == "" {
		return normalizeTerms(terms), nil
	}
	b, err := os.ReadFile(filePath)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not read keyterms file %s", filePath), err)
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		terms = append(terms, line)
	}
	return normalizeTerms(terms), nil
}

func normalizeTerms(terms []string) []string {
	out := make([]string, 0, len(terms))
	for _, term := range terms {
		term = strings.TrimSpace(term)
		if term != "" {
			out = append(out, term)
		}
	}
	return out
}

func validateKeyterms(terms []string) error {
	if len(terms) > 1000 {
		return apperr.New(apperr.CodeInvalidInput, "keyterms cannot exceed 1000 entries")
	}
	for _, term := range terms {
		if len([]rune(term)) >= 50 {
			return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("keyterm %q must be shorter than 50 characters", term))
		}
		if len(strings.Fields(term)) > 5 {
			return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("keyterm %q must contain at most 5 words", term))
		}
		if strings.ContainsAny(term, `<>[]{}\`) {
			return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("keyterm %q contains unsupported characters", term))
		}
	}
	return nil
}

func collectSpeakerNames(flagNames []string, filePath string) ([]string, error) {
	names := make([]string, 0, len(flagNames))
	if filePath != "" {
		b, err := os.ReadFile(filePath)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not read speaker names file %s", filePath), err)
		}
		for line := range strings.SplitSeq(string(b), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			names = append(names, line)
		}
	}
	for _, name := range flagNames {
		if strings.ContainsAny(name, "\r\n") {
			return nil, apperr.New(apperr.CodeInvalidInput, "--speaker-name cannot contain newlines")
		}
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, apperr.New(apperr.CodeInvalidInput, "--speaker-name cannot be empty")
		}
		names = append(names, name)
	}
	return names, nil
}

func validateSpeakerNames(names []string, speakers int) error {
	if len(names) > 32 {
		return apperr.New(apperr.CodeInvalidInput, "speaker names cannot exceed 32 entries")
	}
	if speakers > 0 && len(names) > speakers {
		return apperr.New(apperr.CodeInvalidInput, "--speakers must be at least the number of speaker names")
	}
	return nil
}

func ensureWritableTarget(path string, force bool) error {
	return ensureWritableTargetWithFlag(path, force, "--force")
}

func ensureWritableTargetWithFlag(path string, overwrite bool, flag string) error {
	if path == "" {
		return nil
	}
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("output path %s is a directory", path))
	} else if err == nil && !overwrite {
		return apperr.New(apperr.CodeFilesystem, fmt.Sprintf("%s already exists; use %s to overwrite", path, flag))
	} else if err != nil && !os.IsNotExist(err) {
		return apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not inspect %s", path), err)
	}
	return nil
}

func validateTranscribePath(inputPath, outputPath string) error {
	canonicalInput, err := canonicalPath(inputPath)
	if err != nil {
		return apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not resolve input path %s", inputPath), err)
	}
	canonicalOutput, err := canonicalPath(outputPath)
	if err != nil {
		return apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not resolve output path %s", outputPath), err)
	}
	if canonicalInput == canonicalOutput {
		return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("output path must differ from input path: %s aliases %s", outputPath, inputPath))
	}
	return nil
}

func canonicalPath(path string) (string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(absPath); err == nil {
		return filepath.Clean(resolved), nil
	}
	dir, file := filepath.Split(absPath)
	if resolvedDir, err := filepath.EvalSymlinks(dir); err == nil {
		absPath = filepath.Join(resolvedDir, file)
	}
	return filepath.Clean(absPath), nil
}

func optionalString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func optionalStringPtr(value *string) any {
	if value == nil || strings.TrimSpace(*value) == "" {
		return nil
	}
	return *value
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func readPayloadArg(in io.Reader, arg string) ([]byte, error) {
	if arg == "-" {
		b, err := io.ReadAll(in)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeFilesystem, "could not read webhook payload from stdin", err)
		}
		return b, nil
	}
	b, err := os.ReadFile(arg)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFilesystem, fmt.Sprintf("could not read webhook payload file %s", arg), err)
	}
	return b, nil
}

func parseWebhookPayload(payload []byte) (string, string, []byte, error) {
	var value any
	if err := jsondecode.Unmarshal(payload, &value); err != nil {
		return "", "", nil, apperr.Wrap(apperr.CodeInvalidInput, "webhook payload is not valid JSON", err)
	}
	jobKey := findStringField(value, "podscribe_job_key")
	if jobKey == "" {
		return "", "", nil, apperr.New(apperr.CodeInvalidInput, "webhook payload does not include podscribe_job_key metadata")
	}
	attemptID := findStringField(value, "podscribe_attempt_id")
	raw, ok := findTranscriptObject(value)
	if !ok {
		return "", "", nil, apperr.New(apperr.CodeInvalidInput, "webhook payload does not include a transcript object")
	}
	return jobKey, attemptID, raw, nil
}

func findStringField(value any, key string) string {
	switch v := value.(type) {
	case map[string]any:
		for name, item := range v {
			if name == key {
				if s, ok := item.(string); ok {
					return strings.TrimSpace(s)
				}
			}
			if found := findStringField(item, key); found != "" {
				return found
			}
		}
	case []any:
		for _, item := range v {
			if found := findStringField(item, key); found != "" {
				return found
			}
		}
	case string:
		trimmed := strings.TrimSpace(v)
		if strings.HasPrefix(trimmed, "{") {
			var nested any
			if err := jsondecode.Unmarshal([]byte(trimmed), &nested); err == nil {
				return findStringField(nested, key)
			}
		}
	}
	return ""
}

func findTranscriptObject(value any) ([]byte, bool) {
	if looksLikeTranscript(value) {
		raw, err := json.Marshal(value)
		return raw, err == nil
	}
	switch v := value.(type) {
	case map[string]any:
		for _, key := range []string{"transcript", "transcription", "data", "result"} {
			if item, ok := v[key]; ok {
				if raw, ok := findTranscriptObject(item); ok {
					return raw, true
				}
			}
		}
		for _, item := range v {
			if raw, ok := findTranscriptObject(item); ok {
				return raw, true
			}
		}
	case []any:
		for _, item := range v {
			if raw, ok := findTranscriptObject(item); ok {
				return raw, true
			}
		}
	}
	return nil, false
}

func looksLikeTranscript(value any) bool {
	v, ok := value.(map[string]any)
	if !ok {
		return false
	}
	for _, key := range []string{"language_code", "text", "words", "transcripts"} {
		if _, ok := v[key]; ok {
			return true
		}
	}
	return false
}

type transcribeProgressPrinter struct {
	mu             sync.Mutex
	w              io.Writer
	lastUploadLine time.Time
	uploadDone     bool
	stopped        bool
	waitStop       chan struct{}
}

const (
	uploadProgressInterval = time.Second
	transcribeWaitInterval = 30 * time.Second
)

func newTranscribeProgressPrinter(w io.Writer) *transcribeProgressPrinter {
	return &transcribeProgressPrinter{
		w:              w,
		lastUploadLine: time.Now().Add(-uploadProgressInterval),
		waitStop:       make(chan struct{}),
	}
}

func progressCallback(progress *transcribeProgressPrinter) func(sdk.TranscriptUploadProgress) {
	if progress == nil {
		return nil
	}
	return progress.ReportUpload
}

func (p *transcribeProgressPrinter) ReportUpload(progress sdk.TranscriptUploadProgress) {
	if progress.SentBytes == 0 {
		return
	}

	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}

	uploadComplete := progress.TotalBytes >= 0 && progress.SentBytes >= progress.TotalBytes
	if !uploadComplete && now.Sub(p.lastUploadLine) < uploadProgressInterval {
		return
	}

	fmt.Fprintf(p.w, "Uploaded %s / %s (%d%%)\n", formatBytes(progress.SentBytes), formatBytes(progress.TotalBytes), uploadPercent(progress.SentBytes, progress.TotalBytes))
	p.lastUploadLine = now

	if uploadComplete && !p.uploadDone {
		p.uploadDone = true
		p.startWaitingLocked(now)
	}
}

func (p *transcribeProgressPrinter) startWaitingLocked(startedAt time.Time) {
	if p.stopped {
		return
	}
	fmt.Fprintln(p.w, "Upload complete; waiting for ElevenLabs to transcribe...")
	go p.waitLoop(startedAt)
}

func (p *transcribeProgressPrinter) waitLoop(startedAt time.Time) {
	ticker := time.NewTicker(transcribeWaitInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			p.mu.Lock()
			if !p.stopped {
				fmt.Fprintf(p.w, "Still waiting for ElevenLabs transcript response (elapsed %s)...\n", formatElapsed(time.Since(startedAt)))
			}
			p.mu.Unlock()
		case <-p.waitStop:
			return
		}
	}
}

func (p *transcribeProgressPrinter) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}
	p.stopped = true
	close(p.waitStop)
}

func uploadPercent(sent, total int64) int {
	if total <= 0 {
		return 100
	}
	if sent <= 0 {
		return 0
	}
	percent := int(float64(sent) / float64(total) * 100)
	if percent > 100 {
		return 100
	}
	return percent
}

func formatBytes(bytes int64) string {
	if bytes < 0 {
		bytes = 0
	}
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	value := float64(bytes)
	for _, unit := range []string{"KiB", "MiB", "GiB", "TiB"} {
		value /= 1024
		if value < 1024 {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
	}
	return fmt.Sprintf("%.1f PiB", value/1024)
}

func formatElapsed(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return d.String()
	}
	minutes := int(d / time.Minute)
	seconds := int((d % time.Minute) / time.Second)
	return fmt.Sprintf("%dm%02ds", minutes, seconds)
}
