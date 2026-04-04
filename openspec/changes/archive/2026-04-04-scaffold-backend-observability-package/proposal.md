# Proposal

## Why

`backend-api` already validates telemetry-related environment variables and
runtime modes, but it still has no shared package that owns the backend
observability contract. We need that package now so the API can initialize
observability through one reusable module before Phase 3 adds fuller
instrumentation and before Phase 9 brings in worker adoption.

## What Changes

- Create a new shared Go module repo, `platform-observability`, for reusable
  backend observability code and documentation.
- Add a backend observability package that exposes one initialization API, one
  shutdown hook, runtime mode selection, common resource labeling, and
  `OBS_TELEMETRY_PROFILE` hook points.
- Define the backend package behavior in an OpenSpec capability so future API
  and worker integrations extend the same contract instead of re-inventing it.
- Wire `backend-api` startup to call the shared package and emit startup
  diagnostics through the shared contract without hardcoding production
  credentials or Phase 3 instrumentation policy.
- Document the package usage and the API integration path for later
  backend-worker adoption.

## Capabilities

### New Capabilities

- `backend-observability-runtime`: a reusable backend observability package
  that owns runtime mode selection, profile hooks, resource labeling, and
  initialization and shutdown behavior for backend services

### Modified Capabilities

- None.

## Impact

- New repository and Go module: `github.com/mpa-forge/platform-observability`
- New backend observability package and repo-local documentation
- `backend-api` startup and config wiring plus tests
- Future Phase 3 and Phase 9 observability work will build on this package
  contract
