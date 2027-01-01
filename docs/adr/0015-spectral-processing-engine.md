# 15. One STFT engine for spectral edits

Status: accepted, 2027-01-01

## Context

Amplifying a faint sound, isolating it, suppressing noise and healing a disturbance are all gains over time and frequency.

## Decision

One overlap-add engine with square root Hann windows and 75 % overlap applies a real gain mask. Left and right travel in one complex transform and share the mask. Frames without edits bypass the transform. Noise suppression is the log-spectral amplitude estimator of Ephraim and Malah with a limit on the reduction. Noise is learned from a selection, or tracked as the 20th percentile in 5 s blocks. Healing lowers a region to the level of the sound before and after it.

## Consequences

Unedited regions are reproduced to rounding error, and the stereo image is stable. Long steady notes look like noise to the tracker, so music needs a noise selection. Healing only attenuates; it does not invent missing sound.

## Alternatives considered

Spectral subtraction (musical noise); neural enhancement (may invent plausible speech, which is unacceptable as evidence; see ADR 20).
