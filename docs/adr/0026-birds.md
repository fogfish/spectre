# 26. Birds are named by BirdNET on this computer

Status: accepted, 2027-01-01

## Context

Users want to know which birds are in a recording. Rules can tell that something chirps, but not the species. No free online service was found that accepts recordings from other programs: the page of BirdNET runs the model in the browser, and the interfaces of BirdWeather and Xeno-canto give access to existing detections and recordings. Sending recordings away would also break [ADR 11](0011-local-single-user-security.md).

## Decision

The BirdNET+ 3.0 model (Apache 2.0, 11,725 classes, 9,788 of them birds) runs on this computer. `spectre setup birds` makes a Python environment with ONNX Runtime and downloads the model and its labels from Zenodo, verified by pinned SHA-256 digests. It never happens implicitly.

The search is a job of its own, started by a button or the agent tool `find_birds`. ffmpeg converts the recording to mono at 32 kHz and pipes it to a short script embedded in the program. The script scores windows of 3 s and reports only birds. Windows of the same species with at most one window between them are one finding of the kind `bird`. The least score is 0.3 at default sensitivity, 0.6 strict and 0.15 eager. A new scan for other features keeps the birds. If the search fails, the recording and its findings stay as they were.

## Consequences

This is the exception to explainable detectors ([ADR 9](0009-explainable-detectors.md)): the evidence is a score, which is not a probability. The model does not tell the frequency, so a finding covers 0 to 16 kHz, and times are exact to 3 s only.

In 5 s clips of ESC-50 at default sensitivity a bird was found in 40 of 40 clips of crows, 40 of 40 of roosters, 39 of 40 of chirping birds and 30 of 40 of hens, and in 18 of 460 clips of other sounds, among them insects, sheep, cows and church bells. Some of those may contain a bird. Whether the species is right was not measured, because ESC-50 does not name it. Chickens are reported as Red Junglefowl, their wild form.

An hour of sound takes about 2 minutes on a computer with 10 cores, too long for every import. Installation takes about 500 MB and needs Python 3.11 or later.

Place and season are not used, so a species that does not live there can be reported. BirdNET has a second model for this, which could be added when recordings carry a location.

## Alternatives considered

The `birdnet` Python package (the same model, but 400 MB more of dependencies and a tree of processes that must be stopped on cancel); running the model in the browser (agents could not use it); ONNX Runtime linked into the program (needs cgo); BirdNET 2.4 (not for commercial use); Perch 2 (needs TensorFlow).
