# 18. Recordings carry their provenance

Status: accepted, 2027-01-01

## Context

Findings from a processed recording are worth little if nobody can tell what was done to it.

## Decision

The SHA-256 of the source file is taken before decoding, and the SHA-256 of the decoded samples after every import and rendering. A version carries the complete list of steps since the import with their parameters and measured outcome.

## Consequences

The same input and steps give the same samples, so a result can be verified by repeating it with the same build on the same platform. The source itself is still not kept (ADR 2): keep the file. This is a record, not a chain of custody: nothing is signed, and a user can edit the files.

## Alternatives considered

Keeping the source (doubles the storage); signatures (need key management that a local tool lacks).
