# platform-observability

Shared observability packages and modules for the platform blueprint.

## Current Scope

This repository currently provides the backend shared observability package used
by backend services during Phase 2 startup wiring and the Phase 3 dual-mode
telemetry policy baseline.

The first consumer is `backend-api`.
Richer instrumentation policy, backend-worker adoption, and frontend or browser
observability work land in later phases.

## Package

- `backendobs`: shared backend startup contract for telemetry mode,
  telemetry profile, resource labels, exporter initialization, and shutdown
  behavior

## Toolchain

- GNU Make or a compatible `make` implementation plus a bash-compatible shell
- Go `1.25.1`

## Setup

Before running bootstrap:

- Keep `platform-blueprint-specs` checked out as a sibling directory if you
  want to use `make doctor` or `make sync-agent-skills`.
- Install GNU Make or a compatible `make` implementation and a
  bash-compatible shell.
- Prefer `mise` or `asdf` for automatic tool installation from
  `.tool-versions`.

Run the setup commands from the repository root:

- Workstation checks: `make doctor`
- Bootstrap: `make bootstrap`

## Validate

- Install git hooks: `make precommit-install`
- Run all checks: `make precommit-run`
- Run lint: `make lint`
- Run tests: `make test`
- Check formatting: `make format-check`

## Package Usage

The package is documented in `docs/backend-observability-runtime.md`.

At a high level, backend services pass:

- service identity: `service name`, `service version`, `environment`
- runtime mode: `disabled`, `direct_otlp`, `collector_gateway`
- telemetry profile: `balanced`, `cost`, `debug`
- OTLP endpoint, Grafana instance ID, and Grafana ingest token when telemetry
  is enabled

The package returns a runtime handle with startup metadata and a shutdown
method that services can call during process teardown.

## Phase 2 Limitations

This repo still does not claim full instrumentation coverage across every
backend integration point. It now owns the shared Phase 3 profile policy for:

- trace sampling defaults per environment and profile
- forced export for errors and high-latency traces
- direct-mode log severity thresholds
- direct-mode request-duration metric reduction in the `cost` profile

Collector-specific downstream processors and full worker adoption still land in
later phases.
