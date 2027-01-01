# 12. Recordings are stored as plain files

Status: accepted, 2026-12-31

## Context

Reopening a recording should not repeat the download and analysis. Markers must survive a restart.

## Decision

Each recording has a directory in the user's cache directory (`-data` overrides it) with `meta.json`, `audio.f32` and `report.json`. Metadata is replaced atomically. Two import jobs run at a time. Display settings live in the browser's local storage; band switches are not saved.

## Consequences

No database. A recording interrupted during import is marked as failed. Operating systems may clean cache directories, so important markers should be kept elsewhere or `-data` should point to a permanent place.

## Alternatives considered

SQLite (an extra dependency for a handful of records).
