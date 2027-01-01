# 1. Go backend with an embedded web interface

Status: accepted, 2026-12-31

## Context

The tool needs a browser interface, any backend, local files and YouTube. Installation should be trivial.

## Decision

One Go binary, standard library only, serves an HTTP API and the web interface embedded with `go:embed`. The interface is plain ES modules, HTML and CSS without a framework or a build step.

## Consequences

There are no third-party dependencies to update. Go gives cheap parallel signal processing. The cost is hand-written canvas and DOM code. `-dev web/static` serves the interface from disk during development.

## Alternatives considered

Electron or a purely client-side page (YouTube is unreachable from a page because of CORS); Python with librosa (heavier installation); React with a bundler (little benefit, as most of the interface is canvas).
