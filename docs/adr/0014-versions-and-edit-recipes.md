# 14. Edits render a new version of a recording

Status: accepted, 2027-01-01

## Context

Forensic and restoration work changes the sound. The original must stay intact, every change must be reversible, and the listener must be able to judge what a change destroyed.

## Decision

An edit recipe is an ordered list of steps (`internal/restore`). Applying it renders a new recording, a version, that refers to its parent. A version always has the length and alignment of its parent. The signals `before` (the parent) and `removed` (parent minus version) are available for playback, pictures and export through the parameter `signal`.

## Consequences

A version is an ordinary recording: viewing, detection, export and further processing need no special cases, and undo is deletion. Listening to `removed` reveals damaged speech or music at once. Each version costs as much disk space as its parent (1.4 GB per hour of stereo), and rendering needs up to twice that for a moment. `before` and `removed` stop working when the parent is deleted.

## Alternatives considered

Processing in the browser during playback (limited algorithms, a second implementation in JavaScript); overwriting with an undo log (the original is at risk).
