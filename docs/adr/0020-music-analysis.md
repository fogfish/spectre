# 20. Music is described by classic signal processing

Status: accepted, 2027-01-01

## Context

Agents and people need tempo, key, chords, notes and form.

## Decision

Spectral flux and dynamic programming give tempo and beats; a chromagram gives major or minor chords per beat; the function of chords, supported by Krumhansl profiles, gives the best sequence of keys; YIN gives the notes of a single voice; novelty of self-similarity and changes of key give sections, each with its own loudness, key and tempo. Every estimate carries a confidence. Loudness follows ITU-R BS.1770, its range EBU Tech 3342.

## Consequences

No models to install, and results are explainable. Limits are stated in the output: notes are valid for one voice only and are left out of sections without one, chords are triads, a constant tempo is assumed within a section, and half or double tempo may be reported. A request covers at most 15 minutes.

Loops of chords shared by relative keys stay ambiguous; the runner-up names the other key.

## Alternatives considered

Key from pitch class profiles alone: overtones of a full mix distort them, and a piece in D minor that ends in E minor was reported as A minor.

Pretrained models for stems, polyphonic transcription and speech enhancement. They are much better at these tasks, but need a Python runtime and large downloads. If needed they should be optional external programs like yt-dlp (ADR 3), and their output must be labelled as generated. Not decided here.
