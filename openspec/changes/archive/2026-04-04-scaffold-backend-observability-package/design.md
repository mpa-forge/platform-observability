# Design

## Context

`backend-api` already carries the environment contract for telemetry mode and
OTLP connection settings, and the planning repo has already locked the
telemetry budget profile rules that later phases must follow. What is missing is
one dedicated shared module that backend services can call during startup so API
and worker code do not each invent their own OpenTelemetry initialization path.

The new repository needs to stay small in Phase 2. It should provide a stable
initialization contract, common resource attributes, and runtime mode and
profile hook points without pretending that the full tracing, metrics, and log
policy from Phase 3 is already implemented. `backend-api` is the first
consumer, and `backend-worker` adoption remains deferred to Phase 9.

## Goals / Non-Goals

**Goals:**

- Create a reusable Go module that backend services can import for
  observability startup wiring.
- Provide one backend initialization API that accepts runtime mode, OTLP
  settings, profile selection, service identity, and logger wiring.
- Keep resource labeling and startup diagnostics consistent across backend
  services.
- Make `backend-api` initialize observability through the shared package now,
  without coupling the API to provider-specific details.
- Preserve room for later Phase 3 instrumentation and Phase 9 worker adoption
  without breaking the Phase 2 surface.

**Non-Goals:**

- Full endpoint, database, or business-operation instrumentation.
- Final sampling, filtering, and Grafana usage-budget enforcement logic.
- Frontend or browser observability work.
- Backend-worker integration in this task.
- A second package hierarchy for every future signal type before there is a
  real consumer need.

## Decisions

### Create one backend package in the new repo

The repo will start as a Go module named
`github.com/mpa-forge/platform-observability` with one backend-focused package.
This keeps the repo useful immediately for `backend-api` while leaving room to
add other packages later.

Alternative considered:

- Create separate repos for backend and frontend observability. Rejected for now
  because Phase 2 only needs backend reuse, and one shared observability repo
  keeps package discovery simpler while the surface is still small.

### Keep the Phase 2 API centered on startup lifecycle

The package will expose a small initialization surface that returns a runtime
handle with shutdown semantics and startup metadata. Internals can create basic
providers and exporters, but consumer call sites only depend on the shared
config and lifecycle contract.

Alternative considered:

- Expose raw tracer, meter, and logger provider construction helpers only.
  Rejected because that would push lifecycle and startup diagnostics back into
  each service instead of centralizing them.

### Preserve the runtime-mode contract and add profile support explicitly

The shared package will accept `disabled`, `direct_otlp`, and
`collector_gateway`, plus `OBS_TELEMETRY_PROFILE`. In Phase 2, the profile acts
as a validated hook point that gets surfaced in startup diagnostics and config,
even if Phase 3 later adds richer profile-driven policy mapping.

Alternative considered:

- Delay `OBS_TELEMETRY_PROFILE` until Phase 3. Rejected because the planning
  repo already treats it as a locked runtime control and the API should stop
  ignoring it.

### Keep backend-api integration thin and honest

`backend-api` will load the shared config, initialize the shared observability
runtime at startup, log the active mode, profile, and version information, and
shut it down on service exit. The API will not claim full instrumentation
coverage yet.

Alternative considered:

- Wait to integrate until Phase 3. Rejected because `P2-T13` is explicitly done
  only when the API initializes through the shared package.

## Risks / Trade-offs

- [Phase 2 package surface grows too wide] -> Keep the public API focused on
  startup configuration, metadata, and shutdown; defer detailed instrumentation
  helpers until they are required.
- [API and future worker need slightly different defaults] -> Make service
  identity explicit in config and keep runtime-mode and profile behavior generic
  rather than API-specific.
- [New shared Go module is awkward for the first downstream consumer before
  release tagging exists] -> Implement the shared repo first, then wire
  `backend-api` against the concrete module state instead of relying on a
  purely local-only workflow.
- [Users mistake startup wiring for full observability coverage] -> Document the
  current limitations in the repo README and package docs, and keep Phase 3
  responsibilities explicit.

## Migration Plan

1. Create the new repo module and OpenSpec capability.
2. Implement the backend observability package, docs, and tests in
   `platform-observability`.
3. Update `backend-api` config and startup wiring to call the shared package.
4. Validate the shared repo and API repo independently.
5. Merge the shared package repo first, then merge the API integration, then
   mark `P2-T13` complete in the planning repo.

## Open Questions

- None for Phase 2. The package will stay backend-only for now, and future
  frontend observability work is already tracked separately in Phase 3.
