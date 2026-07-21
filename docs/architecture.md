# Architecture

`podscribe` keeps the command surface small and the implementation testable.

- `cmd/podscribe` is only process entrypoint glue.
- `internal/cli` owns Cobra commands, flag validation, progress, and file writes.
- `internal/config` owns config paths, auth precedence, and base URL resolution.
- `internal/elevenlabs` wraps SDK client setup, local file upload helpers, API error normalization, and raw read-only requests; SDK types are the transcript/request contract.
- `internal/jobstore` owns local resume/idempotency records, audio/request hashing, and atomic cache writes.
- `internal/audioextract` owns `ffmpeg`-backed video-to-audio extraction for upload optimization.
- `internal/audiomerge` owns `ffprobe` duration inspection and `ffmpeg`-backed speaker-track multichannel merging or mixdown.
- `internal/media` owns source-independent timeline slices plus `ffmpeg`-backed single clips and multi-slice audio, video, or aligned-stem edits.
- `internal/locate` maps selected transcript fragments back to cached word-level timings.
- `internal/transcriptedit` parses generated Markdown, validates deletion-only edits, and maps retained words to media slices.
- `internal/render` turns ElevenLabs word timing into editable Markdown transcript blocks and SRT/WebVTT subtitle cues.
- `internal/output` owns the JSON envelope and secret redaction policy.

The ElevenLabs SDK streams transcription uploads instead of buffering long podcast files in memory. It reports file-byte progress through a callback, and the CLI renders that progress only on stderr so JSON stdout remains parseable.

Single-video transcription is a pre-upload transform. For known video extensions, the CLI hashes and records the original video path, then uses `ffmpeg` to create a temporary `.m4a` only after a cache miss. It copies the first audio stream when possible and falls back to AAC transcoding when the stream cannot be copied into the `.m4a` container. The temporary audio is the only media uploaded to ElevenLabs; local render metadata and cache lookup remain anchored to the original video file.

Speaker-track transcription is a pre-upload transform. The CLI hashes the ordered source track contents and offsets for cache identity, then uses `ffprobe` and `ffmpeg` to create a temporary FLAC only when a cache miss needs a new ElevenLabs upload. Default track mode preserves each file as a separate channel and sends ElevenLabs multichannel fields. `--track-mixdown` instead mixes the tracks into one normal audio upload and uses track names as default diarization speaker names. Track names stay local render metadata; they are not part of the remote request hash.

Resume and idempotency are client-side. Before a transcription upload, the CLI resolves the ElevenLabs `user_id`, hashes the source media and remote request options, and looks up `~/.podscribe/jobs/v1/<job-key>.json`. Completed jobs are rendered from cached raw JSON, and generated Markdown includes the job key so an edited copy can resolve the authoritative word timings after it is moved or read from stdin. Local Markdown, raw JSON, and subtitle output choices stay out of the remote request hash. Pending or submitted jobs block automatic resubmission unless `--force` is set, because ElevenLabs does not expose historical partial batch transcripts and a previous upload may already have been accepted.

Transcript locate is local-only. It searches cached word timings, optional `--clip-out` extraction shells out to `ffmpeg`, and optional clip subtitles are rendered from the same cached word range with timestamps rebased to the clip start. Audio clip outputs use stream copy. Video clip outputs are inferred from common video file extensions and are re-encoded with container-appropriate codecs for accurate cuts.

Transcript editing is also local-only. Edited Markdown tokens must form a unique, order-preserving subsequence of the cached transcript, which limits the first version to deleting complete words. The planner rejects inserted or reordered text, partial provider words, deletion of all spoken words, and retained/deleted speech that overlaps across channels. Adjacent word-timing gaps provide silence-aware boundaries, represented as source-independent `media.Slice` values.

Before rendering an edit, the CLI recomputes the original single-source or ordered multitrack content hash. `media.Edit` applies the retained slices to one audio/video source or every original track with its recorded offset. Audio tracks are padded where necessary so all edited stems remain aligned. ffmpeg writes sibling staging files; outputs are published only after every staged file is present and nonempty, with rollback of replaced files on ordinary publication errors. This protects normal failures and cancellation but does not claim crash-atomic publication across multiple filesystem paths.
