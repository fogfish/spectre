# 5. Columns keep the peak, not the average

Status: accepted, 2026-12-31

## Context

In a one-hour view one column covers seconds. Averaging hides short events.

## Decision

Every column takes the maximum level per bin over overlapping frames that cover all of its samples. The same rule applies when several bins share a pixel.

## Consequences

A click is visible at any zoom. Noise looks a few dB louder when zoomed out, therefore levels should be read when zoomed in.

## Alternatives considered

Mean power; sampling one frame per column (misses events).
