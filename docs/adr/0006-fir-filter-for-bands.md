# 6. Muting uses a linear phase FIR filter

Status: accepted, 2026-12-31

## Context

Listening with bands off needs steep edges, any combination of bands, and glitch-free switching.

## Decision

The audible ranges define one Blackman windowed-sinc filter with a transition of about 35 Hz and more than 70 dB rejection. The browser runs it in a `ConvolverNode`. Two convolvers alternate: the new filter fills its history, then fades in within 30 ms. The same formula in Go produces the exported WAV; both implementations are tested against the same requirements.

## Consequences

Any set of ranges costs the same. Linear phase keeps waveforms aligned; the 85 ms delay is subtracted from the playhead and removed from exports. A change is heard after about 0.2 s. Very steep edges can ring faintly.

## Alternatives considered

Chained biquads (shallow slopes, phase shifts, cost per band); STFT masking in an AudioWorklet (more code and time aliasing).
