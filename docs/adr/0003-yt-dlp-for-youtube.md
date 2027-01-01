# 3. yt-dlp downloads YouTube audio

Status: accepted, 2026-12-31

## Context

YouTube has no official API for audio, and its delivery changes often.

## Decision

The backend runs `yt-dlp` as a separate program. It is taken from `$SPECTRE_YTDLP`, from the copy installed by `spectre setup`, or from `PATH`. `setup` downloads the latest official release and verifies its published SHA-256 checksum. It never happens implicitly. If deno is absent, Node.js is offered to yt-dlp as the JavaScript runtime it needs.

## Consequences

yt-dlp can be updated without rebuilding spectre: run `spectre setup` again when downloads start to fail. Only YouTube hosts are accepted; the 11-character video id is extracted and the URL is rebuilt, so user input never reaches the command line as is. Playlists and live streams are not supported. The user is responsible for having the right to download a video; YouTube's terms restrict downloading.

## Alternatives considered

A Go YouTube library (breaks whenever YouTube changes); capturing the audio of an embedded player (not permitted by browsers).
