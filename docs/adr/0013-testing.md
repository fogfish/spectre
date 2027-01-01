# 13. Testing strategy

Status: accepted, 2026-12-31

## Context

Signal processing errors look plausible on screen.

## Decision

Go tests compare the FFT with a direct transform, filters with their specification, and detectors with planted defects and clean controls. HTTP tests run the full import with ffmpeg and measure exported audio. JavaScript modules without DOM access are tested by the Node.js test runner. The complete interface was checked once in headless Chromium, including the level of a muted band at the audio output and a real YouTube import.

## Consequences

All tests run at full speed; the race detector, which slows signal processing about 20 times, runs a shorter set (`-short`) that covers the same concurrent code. `make test` needs Go, ffmpeg and Node.js, and no packages or network. The browser check is not part of the repository, because it needs Playwright; interface regressions have to be checked by hand.

## Alternatives considered

Committing a Playwright suite (adds a package tree and a browser download).
