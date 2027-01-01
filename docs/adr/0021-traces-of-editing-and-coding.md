# 21. Traces of editing and coding are measured, never judged

Status: accepted, 2027-01-01

## Context

Forensic users ask whether a recording was cut, copied together or coded before.

## Decision

`internal/forensic` runs four checks on request. Coding: the transforms of MP3, AAC (sine and KBD windows) and Vorbis are applied at every frame position; coefficients that the encoder rounded to zero vanish at one position only. A shift of this position inside of the recording is reported as a splice. Mains: the phase of hum before and after every moment is extrapolated; a jump is a splice. Copies: passages of 0.1 s or more that repeat sample by sample. Background: the quietest level of 16 bands before and after. The result includes notes on what each check could and could not see.

## Consequences

Real encoders are part of the tests, and cuts are located within 60 ms. Resampling, very high bit rates and a later lossy coding hide the grid; Opus and AC-3 are not recognised; a cut by a multiple of the frame length is invisible. Loops in electronic music are copies, and a new part of a song changes the background. The interface never says that a recording is genuine.

## Alternatives considered

A single score of authenticity (suggests certainty that does not exist); classifiers trained on manipulated audio (unexplained, fail on unknown devices).
