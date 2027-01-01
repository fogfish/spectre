# 7. Band model: layouts, mute, solo and custom ranges

Status: accepted, 2026-12-31

## Context

The audio must be split into multiple bands that can be switched off.

## Decision

Three layouts tile the spectrum from 0 Hz to Nyquist: named bands, octaves and third octaves. Each band has mute and solo. Any range selected on the spectrogram can be muted or soloed too. Solo restricts playback to the soloed ranges; mute always wins. Muted ranges are shaded, and a lane per band shows its level over time.

## Consequences

The picture always tells what is heard. Changing the layout resets band switches but keeps custom ranges.

## Alternatives considered

Gain sliders per band (an equaliser is a different tool); fixed bands only.
