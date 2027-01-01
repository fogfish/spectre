# 4. Spectrograms are computed on the server per view

Status: accepted, 2026-12-31

## Context

Zoom must reveal real detail, and an hour of audio must not exhaust browser memory.

## Decision

The browser asks for a time range, a number of columns, an FFT size, a window and a channel. The server computes exactly that from the file on all cores and returns raw frequency bins, one byte each (0.59 dB steps, -140 to +10 dBFS). Frequency zoom, scale, colors and level range are applied in the browser without a request.

## Consequences

Memory use does not depend on duration. Measured on an Apple M2 Pro with one hour of 48 kHz stereo: full view 0.8 s, 10 s view 0.01 s. While a new view loads, the overview data is shown stretched. Bytes limit accuracy to about 0.3 dB, which is enough for display.

## Alternatives considered

STFT in Web Workers (needs all samples in the browser); precomputed image tiles (fixed FFT settings, much storage).
