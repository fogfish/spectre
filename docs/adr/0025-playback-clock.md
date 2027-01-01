# 25. Playback schedules samples on the audio clock

Status: accepted, 2027-01-01. Replaces the playback part of [ADR 8](0008-streaming-playback.md)

## Context

The playhead must show what is heard. The player of ADR 8 derived it from `currentTime` of a media element minus a fixed delay. Measured with a click track, the time between that clock and the sound is not fixed: in WebKit it moved by 150 ms after the first second and by up to 0.7 s after a change of speed; in Chrome it was 20–40 ms off at low speeds. After a seek or a pause the playhead also left the sound that was still on its way through the filter.

## Decision

The player reads ranges of the same 16 bit WAV, and schedules them as short buffers in an `AudioContext` that has the sample rate of the recording, 3 s ahead. A timeline records which position begins at which time of the audio clock. The playhead is the position at the current time minus the delay of the filter and the output latency reported by the browser. Speed with preserved pitch is a WSOLA time stretch in JavaScript, whose frames are centred on their nominal position.

## Consequences

With the same measurement in Chrome and WebKit the playhead is within 1 ms of the sound at normal speed, except for up to 6 ms right after a seek, and within about 16 ms at other speeds. Data that arrives late moves the timeline instead of breaking it. Memory stays at a few seconds of audio. The output latency is still what the browser reports; a wireless device that reports it wrongly shifts the playhead by a constant.

## Alternatives considered

Corrections measured for each browser and speed (they change during playback); an `AudioWorklet` (not available when the tool is served to another computer without HTTPS).
