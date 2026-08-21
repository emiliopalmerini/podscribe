# podscribe

`podscribe` is a Go CLI for creating and working with ElevenLabs speech-to-text transcripts.

## Install

With Go:

```bash
go install github.com/emiliopalmerini/podscribe/cmd/podscribe@latest
```

With Nix:

```bash
nix run github:emiliopalmerini/podscribe -- doctor
nix profile install github:emiliopalmerini/podscribe
```

Prebuilt release archives for macOS, Linux, and Windows are published from tagged GitHub releases. Verify downloads with the published SHA-256 checksum file.

## Configure

Podscribe uses named provider profiles. Local credentials are stored in the OS
keychain, never in `~/.podscribe/config.json` or command-line arguments:

```bash
podscribe init
podscribe doctor
```

`init` reads the ElevenLabs API key from a terminal without echoing it. Select a
named profile or residency region when needed:

```bash
podscribe --profile work init --provider elevenlabs --region eu
podscribe --profile work doctor
```

Supported ElevenLabs regions are `global`, `eu`, and `india`. Their official
HTTPS endpoints are selected by the provider; arbitrary base URLs are not
accepted. Remove a profile's keychain credential with:

```bash
podscribe --profile work logout
```

For CI, containers, and Linux sessions without Secret Service, the provider
environment variable takes precedence over the keychain:

```bash
export ELEVENLABS_API_KEY=...
podscribe doctor
```

On first use, a legacy plaintext `api_key` is written to the keychain before the
config is atomically rewritten as a secret-free version 2 profile. Migration
stops without changing the old file if the keychain write fails. A legacy
custom `base_url` must be removed or changed to an official residency endpoint
before migration.

## Transcribe

`transcribe` accepts exactly one prepared media input and produces one normalized transcript JSON object:

```bash
podscribe transcribe episode.mp3 > episode.json
podscribe transcribe episode.mp4 > episode.json
podscribe transcribe - --input-name episode.flac > episode.json
```

File inputs, including ElevenLabs-supported video files, are uploaded unchanged. `-` reads media from stdin and requires `--input-name` so ElevenLabs receives a meaningful filename and extension. The exact name is used in the multipart upload.

Stdin is spooled to a private temporary file after argument and authentication validation. Seekable bytes are required for hashing, caching, upload-size reporting, retries, and replayability. Empty stdin is rejected and temporary files are removed after the command finishes.

Successful stdout contains only normalized transcript JSON followed by a newline. Progress, cache reuse, warnings, and diagnostics go to stderr. `--quiet` suppresses non-error diagnostics.

Write the same JSON artifact atomically to a file and leave stdout empty:

```bash
podscribe transcribe episode.mp3 --out episode.json
podscribe transcribe episode.mp3 --out episode.json --overwrite
```

`--out -` is equivalent to the default stdout behavior. The global `--json` flag is status-envelope mode for administrative commands and is rejected by `transcribe`, whose stdout is already transcript JSON.

Useful remote transcription options include:

```bash
podscribe transcribe episode.mp3 \
  --diarize \
  --speakers 2 \
  --speaker-name "Emilio Palmerini" \
  --speaker-name "Guest" \
  --keyterm "Podscribe" \
  --clean \
  > episode.json
```

Speaker names imply diarization and determine `--speakers` when it is omitted. Reusable names and keyterms can be read from `--speaker-names-file` and `--keyterms-file`; blank lines and lines beginning with `#` are ignored.

### Input Format

`--file-format` defaults to `other`, which covers normal container formats such as MP3, FLAC, WAV, MP4, and MOV. Prepared headerless 16 kHz signed 16-bit little-endian PCM uses:

```bash
podscribe transcribe episode.pcm \
  --file-format pcm_s16le_16 \
  > episode.json
```

The supported values are exactly `other` and `pcm_s16le_16`.

For a prepared multichannel input, pass `--multi-channel`. Podscribe sends `use_multi_channel=true` and requests combined multichannel output:

```bash
podscribe transcribe episode.flac \
  --multi-channel \
  > episode.json
```

Multichannel mode cannot be combined with diarization or speaker-name options.

## Media Pipelines

Media preparation belongs before Podscribe in a pipeline. Enable `pipefail` so an upstream conversion failure is not hidden by a downstream command:

```bash
set -o pipefail

ffmpeg -hide_banner -loglevel error \
  -i episode.mp4 -map 0:a:0 -vn \
  -c:a flac -f flac pipe:1 |
podscribe transcribe - \
  --input-name episode.flac \
  > episode.json
```

Prepared multichannel input composes the same way:

```bash
set -o pipefail

ffmpeg ... -c:a flac -f flac pipe:1 |
podscribe transcribe - \
  --input-name episode.flac \
  --multi-channel \
  > episode.json
```

`ffmpeg` in these examples is optional external tooling invoked by the shell. It is not a Podscribe dependency and is never discovered or executed by Podscribe.

## Transcript Pipelines

Transcript transformations are local Unix filters. They read normalized transcript JSON from stdin, `-`, or a file and write only the selected artifact to stdout:

```bash
podscribe transcribe episode.mp3 |
podscribe transcripts render --format markdown \
  --source-file episode.mp3 \
  > episode.md

podscribe transcripts render --format srt < episode.json > episode.srt
podscribe transcripts render episode.json --format vtt > episode.vtt
```

Markdown rendering supports `--title`, `--source-file`, `--model`, `--diarize`, `--timestamps`, and speaker names. SRT and VTT rendering support speaker names and `--no-speaker-labels`. Render commands reject global `--json` because stdout belongs to the artifact.

Fetch or delete remote ElevenLabs transcripts:

```bash
podscribe transcripts get <transcription-id> > transcript.json
podscribe transcripts get <transcription-id> --out transcript.json
podscribe transcripts delete <transcription-id> --yes
```

Cached transcripts can also produce subtitle files:

```bash
podscribe transcripts subtitles episode.mp3 --format both
podscribe transcripts subtitles episode.mp3 \
  --format srt \
  --out episode.srt
```

Locate selected text in cached word timings without touching source media:

```bash
podscribe transcripts locate episode.mp3 --text "Welcome back"
cat selected.txt | podscribe transcripts locate episode.mp3 --text -
podscribe transcripts locate --job-key <job-key> --text "Welcome back"
```

Locate returns timestamps and uses neutral `Source` terminology. It never creates media clips.

## Async Submission

Webhook submission is intentionally separate because it returns a receipt rather than a transcript:

```bash
podscribe submit episode.mp3 --webhook-id <webhook-id>
podscribe --json submit episode.mp3 --webhook-id <webhook-id>
```

Import the received ElevenLabs payload into the pending local cache record:

```bash
podscribe transcripts import-webhook payload.json
```

After import, `transcribe` for the same input and options returns the cached transcript without another paid request.

## Cache

Completed transcripts are stored under `~/.podscribe/jobs/v1` before they are written to stdout or `--out`. A broken downstream pipe therefore does not trigger another paid transcription on the next run.

Cache identity includes:

- the prepared input bytes;
- the provider-visible upload filename;
- the provider account namespace and official regional endpoint;
- all remote transcription options, including `--multi-channel` and `--file-format`;
- the `podscribe:prepared-media:v2` input contract.

The new input contract deliberately does not match legacy jobs. In particular, an old video job hashed the original video while uploading extracted audio, so it must not be reused for a new direct-video upload.

Existing cache records remain readable. Legacy source and output paths can still select completed records for transcript lookup and subtitles. Legacy stdin and multitrack jobs have no durable source path and are recoverable with an explicit `--job-key`. Deprecated `input_tracks` metadata remains decodable, but new jobs never create it.

Use `--retranscribe` to bypass a completed cache and request a new paid transcription. If that replacement fails, the previous completed record remains available.

## JSON Status

Global `--json` emits status envelopes for commands such as `doctor`, `submit`, and cached administrative operations:

```json
{
  "ok": true,
  "data": {
    "cache_status": "submitted"
  }
}
```

Errors use the same envelope when `--json` is active. Without it, errors go to stderr. Known credential fields and active credential values are redacted from raw API responses; token-like fields are redacted from errors. Invalid input exits with status 2, SIGINT with 130, SIGTERM with 143, and other failures with 1.

## Development

Use the Nix development shell for pinned tooling:

```bash
nix develop
```

Or use the local Go toolchain:

```bash
make build
make test
make vet
make check
```

`make check` formats Go files, runs `go vet`, and runs the full test suite. `nix flake check` validates the Nix package and checks. No live ElevenLabs calls run in CI.

Read [AGENTS.md](AGENTS.md) before contributing.

## License

Podscribe is released under the [MIT License](LICENSE).
