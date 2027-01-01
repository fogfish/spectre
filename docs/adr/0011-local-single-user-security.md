# 11. Local single-user service

Status: accepted, 2026-12-31

## Context

The tool runs on the user's computer, without accounts, and invokes external programs.

## Decision

It listens on 127.0.0.1:7373. Requests with a non-loopback host name are refused (DNS rebinding), as are state-changing requests from other origins. A content security policy blocks foreign scripts, and names from files are always inserted as text. Listening on another address is possible with `-addr` and prints a warning.

## Consequences

Nothing leaves the computer except YouTube downloads and `spectre setup`. Birds are named on this computer as well ([ADR 26](0026-birds.md)). There is no authentication, so the tool must not be exposed to an untrusted network.

## Alternatives considered

Accounts and tokens (no value on a personal machine).
