# 2. ffmpeg decodes every input

Status: accepted, 2026-12-31

## Context

Users bring MP3, AAC, FLAC, Opus, WAV and video files. Browser decoders differ, resample silently and load whole files into memory.

## Decision

`ffprobe` and `ffmpeg` convert the first audio stream to raw interleaved float32 at its native rate (at most 192 kHz), mono or stereo. Protocols are restricted to local files. Recordings are limited to 4 hours.

## Consequences

Any format ffmpeg reads is supported, and analysis sees the original sample rate and over-range peaks. ffmpeg must be installed. Decoded audio takes about 1.4 GB per hour of 48 kHz stereo; the source copy is removed after decoding and deleting a recording frees the space. More than two channels are mixed to stereo.

## Alternatives considered

`decodeAudioData` in the browser; pure Go decoders (incomplete format coverage).
