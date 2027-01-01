# 27. A view of narrow lines

Status: accepted, 2027-01-01

## Context

Distant engines and aircraft are faint narrow lines under wind and steps. The view above noise (ADR 17) compares each frequency with its own median over the recording: gusts and steps stay bright, and a steady line becomes background.

## Decision

The view **Lines** shows levels above the median of the 20 bins to either side at the same moment, which the search for aircraft uses too (ADR 24). Levels are averaged over four windows where the zoom shows more detail than that. The web interface computes it from the matrix that it has; the cursor, the meters and the spectrum keep true levels. `render_picture` has the same view for agents. The two implementations share numbers in their tests.

## Consequences

Steady and gliding lines stay visible at any zoom, and broadband sounds disappear. Broad calls of birds, clicks and wind can not be judged in this view, so it is not the default. The range of frequencies compared depends on the window: 16384 samples suit low engines.

## Alternatives considered

Filtering on the server (one implementation, but the matrix would be sent twice). Replacing the view above noise (it shows broad sounds, which this one hides).
