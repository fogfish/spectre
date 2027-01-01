# 23. Free-form selections, and hearing only what is selected

Status: accepted, 2027-01-01

## Context

Sounds have shapes that a rectangle does not follow, and a faint sound is easier to judge alone.

## Decision

A selection may be a closed polygon of points in seconds and hertz, filled by the even-odd rule. Gain, isolation and healing accept it; other functions use its bounding box. Playing a selection with frequencies renders only that area on the server with the same engine as the edits (ADR 15) and plays it at its place on the time axis. It can be saved too.

## Consequences

What is heard is exactly what an isolation would produce, with the time resolution of its transform (up to 85 ms). There is a short delay before playback, and areas longer than 10 minutes are refused. Muted bands stay muted. The polygon test exists in Go and in JavaScript, and both are tested with the same shape.

## Alternatives considered

The playback filter of ADR 6 (can not follow a shape in time, and needs 0.2 s to change); masks as bitmaps (large, tied to one zoom).
