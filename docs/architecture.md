# Architecture

`podscribe` keeps the command surface small and the implementation testable.

- `cmd/podscribe` is only process entrypoint glue.
- `internal/cli` owns Cobra commands, flag validation, progress, and output orchestration.
- `internal/config` owns config paths, auth precedence, and base URL resolution.
- `internal/elevenlabs` wraps SDK client setup, local file upload helpers, API error normalization, and raw read-only requests; SDK types are the transcript/request contract.
- `internal/jobstore` owns local resume/idempotency records, audio/request hashing, and atomic cache writes.
- `internal/audioextract` owns `ffmpeg`-backed video-to-audio extraction for upload optimization.
- `internal/audiomerge` owns `ffprobe` duration inspection and `ffmpeg`-backed speaker-track multichannel merging or mixdown.
- `internal/mediaclip` owns `ffmpeg`-backed local audio and video segment extraction.
- `internal/locate` maps selected transcript fragments back to cached word-level timings.
- `internal/render` turns ElevenLabs word timing into editable Markdown transcript blocks and SRT/WebVTT subtitle cues.
- `internal/output` owns the JSON envelope and secret redaction policy.
- `internal/filewrite` owns atomic same-directory commits for generated text and config files.

The ElevenLabs SDK streams transcription uploads instead of buffering long podcast files in memory. It reports file-byte progress through a callback, and the CLI renders that progress only on stderr so JSON stdout remains parseable.

`transcribe - --input-name <filename>` spools stdin once to a private temporary file. This keeps content hashing, cache lookup, upload retries, video detection, and `ffmpeg` preprocessing on one rewindable byte sequence. Temporary stdin paths are never persisted as source media paths.

Single-video transcription is a pre-upload transform. For known video extensions, the CLI hashes and records the original video path, then uses `ffmpeg` to create a temporary `.m4a` only after a cache miss. It copies the first audio stream when possible and falls back to AAC transcoding when the stream cannot be copied into the `.m4a` container. The temporary audio is the only media uploaded to ElevenLabs; local render metadata and cache lookup remain anchored to the original video file.

Speaker-track transcription is a pre-upload transform. The CLI hashes the ordered source track contents and offsets for cache identity, then uses `ffprobe` and `ffmpeg` to create a temporary FLAC only when a cache miss needs a new ElevenLabs upload. Default track mode preserves each file as a separate channel and sends ElevenLabs multichannel fields. `--track-mixdown` instead mixes the tracks into one normal audio upload and uses track names as default diarization speaker names. Track names stay local render metadata; they are not part of the remote request hash.

Completed-result reuse and duplicate suppression are client-side. Before a transcription upload, the CLI resolves the ElevenLabs `user_id`, hashes the source media and remote request options, and looks up `~/.podscribe/jobs/v1/<job-key>.json`. Completed jobs are rendered from cached normalized transcript JSON. Local Markdown, normalized JSON, and subtitle output choices stay out of the remote request hash. `--overwrite` changes only local output policy. Pending or submitted jobs block automatic resubmission unless `--retranscribe` is set, because ElevenLabs does not expose historical partial batch transcripts and a previous upload may already have been accepted. A failed replacement request does not replace an existing completed cache record.

Provider-independent rendering is also exposed as a Unix filter. `render markdown`, `render srt`, and `render vtt` decode normalized transcript JSON from stdin or a named file and write only the requested artifact to stdout. These commands do not resolve config, call ElevenLabs, or depend on local job cache state.

Generated Markdown, normalized JSON, subtitle, and config files are committed through same-directory temporary files. Transcription validates the complete input/output path set before provider work so outputs cannot alias source media or one another.

Transcript locate is local-only. It searches cached word timings, optional `--clip-out` extraction shells out to `ffmpeg`, and optional clip subtitles are rendered from the same cached word range with timestamps rebased to the clip start. Audio clip outputs use stream copy. Video clip outputs are inferred from common video file extensions and are re-encoded with container-appropriate codecs for accurate cuts.
