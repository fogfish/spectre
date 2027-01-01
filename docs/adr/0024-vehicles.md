# 24. Vehicles are found by harmonic series and smooth swells

Status: accepted, 2027-01-01

## Context

Cars, aircraft and helicopters are common in field recordings, and where they occur helps to date, place or clean a recording. Findings must stay explainable (ADR 9).

## Decision

One finding kind, `vehicle`, has three forms.

| Title | Rule at default sensitivity |
|---|---|
| Engine, propeller or rotor | harmonic series of 14 to 140 Hz, lines 4.5 dB above the gaps between them, for 2.5 s or longer |
| Vehicle passing by | the same, and the pitch falls by 4 % or more around the loudest moment; the Doppler formula gives a lower bound of the speed |
| Possible vehicle passing by | noise of 200 Hz to 4 kHz that rises and fades by 8 dB without ripple or lines |

The fundamental is followed by dynamic programming. A series locked to 50, 60, 100 or 120 Hz is left to the hum detector. Passages are dropped as music when the pitches held within 30 s of them fit one grid of semitones, whatever its tuning.

A harmonic series is dropped as speech when a voice of the same pitch (within 20 %) explains it. The pitch is followed again in windows of about 45 ms. A voice has a clear pitch for more than 30 % of the time, glides by more than 8 semitones per second for more than 35 % of that time, and starts anew more often than 0.8 times per second. A motor of the same pitch lasts and changes slowly.

## Consequences

The type of vehicle is not named: helicopters, propeller aircraft and car engines overlap in pitch. In 5 s clips of ESC-50 the rule for engines found 25 of 40 helicopters, 22 of 40 engines, 18 of 40 airplanes and none of 40 trains. Of 430 clips of other sounds that were not used for tuning, 9 were reported, 3 of them washing machines. Other motors can not be told from vehicles. Jets and distant traffic have no harmonic series and are found only when they swell and fade; surf and wind can look the same. Horns and sirens are not searched for. A single long note can pass as an engine. In a narrated film with music the check for speech removed all 13 false findings of an eager scan, and it removed none of the findings in the 120 clips of helicopters, engines and airplanes. A deep voice can still be reported by an eager scan when the series found is an octave below its pitch. A motor close in pitch to a voice over it can be lost: with synthetic speech mixed over three of these clips, 1 of 17 findings of an eager scan was dropped. Analysis makes one more pass over the recording. Thresholds were tuned on the other clips of ESC-50, 15 longer recordings from Wikimedia Commons and music.

## Alternatives considered

A pretrained audio tagger such as YAMNet or PANNs (names the type and finds more, but needs a model file and a runtime, and gives no evidence).
