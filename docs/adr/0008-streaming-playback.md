# 8. Playback streams WAV through a media element

Status: accepted, 2026-12-31; the media element is replaced by [ADR 25](0025-playback-clock.md), the WAV with byte ranges remains

## Context

An hour of stereo float audio as an `AudioBuffer` takes over 1 GB of browser memory.

## Decision

The server presents decoded audio as a 16 bit WAV, converted on the fly, with byte range support. An `<audio>` element plays it into the Web Audio graph.

## Consequences

Seeking is immediate at any duration, and speed control with preserved pitch comes for free. Loop points are checked once per frame, so a loop is accurate to about 20 ms. Playback clips over-range peaks at 16 bit; analysis and the 24 bit export start from float samples.

## Alternatives considered

`AudioBufferSourceNode` (memory); serving the original file (browser format support varies).
