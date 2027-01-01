# 10. Dark interface, perceptual color maps, one highlight color

Status: accepted, 2026-12-31

## Context

Highlights must stand out from a colorful spectrogram, and color must not distort levels.

## Decision

The interface is dark only. Color maps have monotonic lightness: magma by default, viridis, blue, gray and inverted gray. Rainbow maps are left out. Findings use one cyan outline with a dark halo, selections are white. Severity is shown in the list by icon shape and color. Frequency is logarithmic by default, with mel and linear as options.

## Consequences

Highlights are legible on every map, and severity does not depend on color alone. The findings list and its CSV export carry the same information as the picture.

## Alternatives considered

Coloring boxes by kind (ten hues over a color map are unreadable); a light theme (most of the screen is the spectrogram).
