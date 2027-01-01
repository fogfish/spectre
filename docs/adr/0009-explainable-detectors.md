# 9. Unusual features are found by explainable detectors

Status: accepted, 2026-12-31

## Context

“Unusual” has no single definition, there is no training data, and users must be able to judge a finding.

## Decision

Separate detectors run after import. Each finding has a time and frequency box, a severity and a sentence with the measured evidence.

| Kind | Rule at default sensitivity |
|---|---|
| clipping | flat tops at the channel peak entered at speed, or runs above full scale |
| click | isolated jump in sample curvature, 10 times the local median, gone within 3 ms |
| dropout | 5 ms to 1 s of digital silence with signal right before and after |
| silence | 1 s or more below -70 dBFS |
| tone, hum | narrow line 15 dB above its surroundings for 80 % of the time; multiples of 50 or 60 Hz are grouped as hum |
| event, burst | third octave energy 8 dB above the 90th percentile of the surrounding minute, without similar peers within 30 s |
| bandlimit | cliff of 20 dB in the average spectrum with nothing above |
| vehicle | harmonic series of an engine or rotor, a horn, a falling whine, or a smooth swell of noise, see [ADR 24](0024-vehicles.md) |
| bird | named by a trained model and only on request, the exception to this record, see [ADR 26](0026-birds.md) |
| phase, balance, dc | negative channel correlation, 6 dB level difference, offset over 0.5 % |

One sensitivity slider scales all thresholds by a factor of 0.5 to 2. At most 150 findings per kind are kept, the most severe first, and the interface shows how many were found in total.

## Consequences

The recurrence rule keeps drum hits and syllables from being reported: without it every beat of a synthetic rhythm was flagged. Its price is that an odd sound repeated often is treated as normal. Tests plant every defect and also check that clean noise and rhythm give no findings and that a full-scale sweep is not mistaken for a defect. Thresholds were tuned on synthetic signals and one speech recording, not on a labelled corpus; findings are hints to check by ear.

## Alternatives considered

Autoencoders or pretrained audio models (heavy, unexplained); a single novelty curve (no frequency location).
