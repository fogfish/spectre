# 24. Vehicles are found by harmonic series, lines and smooth swells

Status: accepted, 2027-01-01

## Context

Cars, aircraft and helicopters are common in field recordings, and where they occur helps to date, place or clean a recording. Findings must stay explainable (ADR 9).

## Decision

One finding kind, `vehicle`, has five forms.

| Title | Rule at default sensitivity |
|---|---|
| Engine, propeller or rotor | harmonic series of 14 to 140 Hz, lines 4.5 dB above the gaps between them, for 2.5 s or longer |
| Vehicle passing by | the same, and the pitch falls by 4 % or more around the loudest moment; the Doppler formula gives a lower bound of the speed |
| Possible vehicle passing by | noise of 200 Hz to 4 kHz that rises and fades by 8 dB without ripple or lines |
| Possible aircraft flying over | a narrow line of 250 Hz to 3.5 kHz, 8 dB above its surroundings, whose pitch falls by 5 % or more during 5 s or longer; or a line of 60 to 250 Hz, 14 dB above its surroundings, that does so during 20 s or longer |
| Vehicle horn | three or more steady lines, 14 dB above their surroundings, that start together and are overtones of one to four notes of 280 to 560 Hz |

The fundamental is followed by dynamic programming. A series locked to 50, 60, 100 or 120 Hz is left to the hum detector. Passages are dropped as music when the pitches held within 30 s of them fit one grid of semitones, whatever its tuning.

Lines are peaks of the spectrum linked from frame to frame. A falling line must be present in more than half of the frames: chance alignments of noise are not. The Doppler formula gives a lower bound of the speed. A source at distance d passes within about d/v, so a fall of many seconds means a far and fast one.

The drone of a distant propeller or rotor may have no overtones that stand out, so the rule for engines misses it. It is looked for below 250 Hz in windows of about 1.4 s, which separate it from wind and traffic; the whine above is looked for in windows of 0.17 s. Each peak is compared with the median of the frequencies around it at the same moment. This removes wind, footsteps and the slope of the spectrum, and keeps narrow lines.

A single note of a horn must last 0.5 s, because short cries have one note as well. Beeps less than 5 s apart are one finding, and a beep that repeats three lines of a clear one within a minute is accepted. Lines that are there all the time, overtones of an engine or a bass note that also sounds below 280 Hz, and passages with four or more different chords are not horns.

A harmonic series is dropped as speech when a voice of the same pitch (within 20 %) explains it. The pitch is followed again in windows of about 45 ms. A voice has a clear pitch for more than 30 % of the time, glides by more than 8 semitones per second for more than 35 % of that time, and starts anew more often than 0.8 times per second. A motor of the same pitch lasts and changes slowly.

## Consequences

The type of vehicle is not named: helicopters, propeller aircraft and car engines overlap in pitch. In 5 s clips of ESC-50 the rule for engines found 25 of 40 helicopters, 22 of 40 engines, 18 of 40 airplanes and none of 40 trains. Of 430 clips of other sounds that were not used for tuning, 9 were reported, 3 of them washing machines. Other motors can not be told from vehicles. Jets and distant traffic have no harmonic series and are found only when they swell and fade; surf and wind can look the same. Sirens are not searched for. A motor that slows down can look like an aircraft.

In ESC-50 the rule for horns found 17 of 40 car horns, and reported 6 of 904 clips of other sounds at default sensitivity. The rule was tuned on these clips, so new recordings may do worse. An eager scan found 21 horns and reported about 33 other clips. The rule for aircraft reported none of the 944 clips, but they last only 5 s, so they say little about it: it was checked on one recording of an hour, by its spectrogram. Short chords of music and alarms can pass as horns.

A single long note can pass as an engine. In a narrated film with music the check for speech removed all 13 false findings of an eager scan, and it removed none of the findings in the 120 clips of helicopters, engines and airplanes. A deep voice can still be reported by an eager scan when the series found is an octave below its pitch. A motor close in pitch to a voice over it can be lost: with synthetic speech mixed over three of these clips, 1 of 17 findings of an eager scan was dropped. Analysis makes three more passes over the recording. Thresholds were tuned on the other clips of ESC-50, 15 longer recordings from Wikimedia Commons and music.

The rule for drones was tuned on two recordings, 26 minutes and one hour long, without known flights. Played backwards, flyovers rise, so falls that are found then are false or are engines that speed up. At 8 dB the longer recording had 10 falls forwards and 8 backwards; at 14 dB it has 3 and 1. Slow engines on the ground can still be reported.

## Alternatives considered

A pretrained audio tagger such as YAMNet or PANNs (names the type and finds more, but needs a model file and a runtime, and gives no evidence).
