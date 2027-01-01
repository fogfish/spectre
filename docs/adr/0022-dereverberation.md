# 22. Dereverberation by prediction and decay

Status: accepted, 2027-01-01

## Context

Reverberation smears speech and music and is not stationary noise, so noise reduction does not remove it.

## Decision

Two stages in blocks of 15 s. Weighted prediction error subtracts the part of each frequency that is a linear combination of its past from 35 to 200 ms before; both channels predict together. Then the decay time is estimated from free decays, and what earlier sound explains at this decay is suppressed by at most 18 dB at default strength.

## Consequences

No knowledge of the room is needed, and dry speech is changed little (-20 dB). The effect is moderate: for a synthetic room with a decay of 0.6 s pauses become 6 to 7 dB quieter and the error against the early sound falls by 2 dB. More strength gives drier pauses and more damage. Steady tones are as predictable as reverberation: sustained notes and hum are weakened at any strength, by 6 dB in a dry synthetic chord progression. The function is meant for speech, and the result warns if the level falls by more than 4 dB. Strength 0 uses prediction only. Echoes later than 0.2 s are only suppressed, not subtracted.

## Alternatives considered

Suppression only (damages the direct sound more); neural dereverberation (see ADR 20).
