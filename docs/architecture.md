# Architecture

Podscribe owns transcription requests and transcript data. Media preparation is outside its process boundary.

## Packages

- `cmd/podscribe` contains process entrypoint and signal handling only.
- `internal/cli` owns Cobra commands, validation, progress, cache orchestration, and stdout/stderr contracts.
- `internal/config` owns secret-free provider profiles, official regional endpoints, and legacy config migration.
- `internal/credentials` owns the injectable OS-keychain boundary. The production implementation uses the reduced `emiliopalmerini/go-keyring` fork.
- `internal/providers` constructs the provider selected by a resolved profile, joining its endpoint and credential at one trust boundary.
- `internal/elevenlabs` wraps SDK setup, seekable file uploads, API error normalization, and read-only raw requests.
- `internal/jobstore` owns cache identity, compatibility records, lookup, and atomic cache writes.
- `internal/render` transforms normalized transcript JSON into Markdown, SRT, or VTT.
- `internal/locate` maps selected transcript text to cached word-level timestamps.
- `internal/output` owns status JSON envelopes and secret redaction.
- `internal/filewrite` owns atomic same-directory file commits.
- `internal/transcription` defines the narrow provider boundary used by CLI workflows.

There are no packages for extraction, probing, conversion, merging, synchronization, or clipping. Podscribe has no runtime dependency on `ffmpeg` or `ffprobe` and never discovers or executes either program. A shell pipeline may invoke optional external media tooling before Podscribe.

## Credentials And Providers

`~/.podscribe/config.json` is schema version 2 and contains profile metadata only. A profile selects a provider and an official region; its credential is stored under the `podscribe` OS-keychain service with a `<provider>/<profile>` account. `ELEVENLABS_API_KEY` overrides the keychain for ElevenLabs so headless CI and containers do not require a desktop secret service. API-key flags and arbitrary base-URL flags do not exist.

Legacy plaintext config migration writes the credential to the keychain first and atomically rewrites the config only after that succeeds. An interrupted rewrite can leave both copies, but never deletes the only copy. Repeating migration is safe because keychain writes replace the same account.

Provider configuration is resolved before `internal/providers` constructs a client. This prevents a credential from one source being combined with an independently overridden destination. Official endpoints require HTTPS. HTTP is accepted only for loopback integration tests, and the HTTP client refuses redirects to a different origin.

## Input Boundary

`transcribe` and `submit` each accept one prepared media file or `-`. A named file is opened and uploaded unchanged, including supported video containers.

Stdin requires `--input-name <filename.ext>`. Validation and authentication resolution happen before stdin is consumed. The stream is then copied once into a private temporary file, while the logical input name remains separate from the random spool path. The logical name is sent as the multipart filename; the spool provides seekable bytes for hashing, size reporting, retries, and replayability. Empty streams fail before cache or provider submission, and deferred cleanup removes the spool.

The provider-visible logical filename is part of cache identity because identical bytes submitted under different container names are not necessarily equivalent requests.

Podscribe does not inspect media extensions except to require an extension in the logical stdin filename. It does not infer audio/video type or inspect container streams.

## Synchronous Flow

The synchronous flow is:

1. Validate arguments, remote options, output ownership, and configured authentication.
2. Resolve the account namespace, rejecting known authentication failures.
3. Resolve or spool the prepared input and open its seekable bytes.
4. Hash that open input and compute the request and job identities.
5. Return a completed cached transcript when available.
6. Claim the job and save a pending record before provider submission.
7. Upload the prepared bytes with the logical filename.
8. Normalize the provider response and save the completed cache record.
9. Write transcript JSON to stdout or atomically to `--out`.

The cache write precedes downstream output. A broken consumer cannot turn a successful paid request into an automatic retranscription. All writes use a per-job OS file lock. Missing and failed jobs are claimed with a status check under that lock, so concurrent processes cannot submit the same paid request. Each provider attempt has a random persisted ID; later state transitions update the latest record only while that attempt still owns the job. Locks are held only while checking and writing local state and are released automatically if the process exits.

`transcribe` owns stdout: success is exactly one normalized transcript JSON object followed by a newline. Diagnostics are written to stderr and are suppressed by `--quiet`. Global status-envelope `--json` is rejected for `transcribe` and transcript render filters.

## Remote Options

Normal container inputs send `file_format=other`; prepared headerless PCM can send `file_format=pcm_s16le_16`.

`--multi-channel` sends `use_multi_channel=true` with `multichannel_output_style=combined`. Podscribe does not create or modify channels. The caller must supply prepared multichannel media.

Both fields are part of the stored remote request and request hash.

## Cache Compatibility

Records remain in `~/.podscribe/jobs/v1` with schema version 1 so existing JSON can still be decoded. Deprecated `InputTrack` and output-path fields remain in the model for old records, but new jobs do not populate multitrack metadata.

New records use compact JSON with a trailing newline. Existing indented records remain readable. Path lookup first decodes only status and path metadata from each record, then fully decodes matching transcripts; `List` continues to fully validate every record.

New jobs use the `podscribe:prepared-media:v2` input contract in their job key. This separates direct prepared-byte uploads from every legacy preprocessing identity. The separation is required for old video jobs, which hashed an original video while uploading extracted audio; those jobs are not equivalent to uploading the original video directly.

Legacy records remain available to cache-backed transcript commands. Records with source or output paths can be selected by path. Legacy stdin and multitrack records generally have no durable source path and require an explicit job key.

## Transcript Commands

`transcripts render --format markdown|srt|vtt` is provider-independent and cache-independent. It decodes one normalized transcript object from stdin or a file and writes only the rendered artifact to stdout.

`transcripts locate` reads cached word timings and returns timestamps. It uses neutral `Source` terminology and performs no source-media operation. `transcripts subtitles` writes transcript-derived subtitle files from completed cache records.

## Async Flow

`submit` owns asynchronous webhook submission and receipt output. It uses the same prepared-input and cache identity rules as `transcribe`, then stores pending/submitted metadata. The job and attempt IDs are sent as webhook metadata. `transcripts import-webhook` rejects stale attempts, merges the normalized transcript into the latest record under the job lock, and marks the job completed.
