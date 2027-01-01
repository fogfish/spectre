# 16. Defects are repaired by models, not by filters

Status: accepted, 2027-01-01

## Context

The detectors find clicks, clipping, dropouts and hum, but a filter that removes them also removes the music.

## Decision

Clicks, clipped peaks and dropouts up to 50 ms are treated as missing samples and replaced by least squares interpolation with an autoregressive model of their surroundings. Restored peaks are never lower than the clipped ones. Hum is modelled as sinusoids at harmonics of a tracked mains frequency and subtracted; the amplitude is limited to 1.5 times its median, and lines that come and go are left alone, which protects bass notes near the same frequency. Repairs use the same detectors as the findings.

## Consequences

Samples outside of a defect are bit-exact for clicks, clipping and dropouts. What is not detected is not repaired: dense crackle needs several passes or a higher sensitivity. Restored peaks may exceed full scale; lower the level before a 24 bit export or export 32 bit float. Long dropouts are left alone and reported.

## Alternatives considered

Low-pass and notch filters (damage the signal, ring); copying neighbouring audio into gaps (fabricates evidence).
