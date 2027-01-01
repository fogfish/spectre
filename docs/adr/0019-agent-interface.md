# 19. AI agents use the tool over MCP

Status: accepted, 2027-01-01

## Context

An agent that composes music can not hear. It needs measurements, symbolic descriptions and pictures of sound, and a way to check its own result.

## Decision

The server answers the Model Context Protocol at `/mcp` (streamable HTTP, stateless, JSON responses), implemented with the standard library. Tools import, describe, list and scan for features, measure, analyse music, render pictures, search, compare and process. Pictures are drawn on the server with axes. Agents and the browser share one library. Import by path is refused when the server listens on a public address. There is no tool to delete. A scan replaces the findings of the recording, for the user too: one recording has one report.

## Consequences

An agent can work in a loop: generate audio, import, compare with a reference, change. The user sees and hears the same recordings. Any program on the computer that reaches the port can read audio files the user can read; this matches the existing trust model (ADR 11). The server must be running.

## Alternatives considered

A separate process over stdio (two owners of one library); only the HTTP API (each agent needs glue code).
