# 17. Spectra are measured from samples, noise is the reference

Status: accepted, 2027-01-01

## Context

The average spectrum was computed from display data: peak-held, rounded to bytes and dependent on zoom. Weak signals are defined by their distance to the noise, not by their absolute level.

## Decision

`/spectrum` averages the power of every half overlapped frame of the range and also returns maximum and median. The view can show levels relative to the median of each frequency over the recording. Peak aggregation (ADR 5) raises noise, therefore the expected peak of Gaussian noise over the aggregated frames and bins is subtracted. `/similar` correlates the selected pattern of level above noise with the entire recording.

## Consequences

Steady noise becomes uniformly dark at any zoom and buried sounds stand out. A sound that is present more than half of the time is regarded as background. The median uses at most 1024 evenly spaced frames.

## Alternatives considered

Raising the color contrast (noise with a slope still hides signals).
