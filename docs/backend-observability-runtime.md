# Backend Observability Runtime

## Purpose

`backendobs` provides the shared backend observability startup contract for the
platform blueprint. Phase 2 uses it to stop `backend-api` from owning its own
telemetry bootstrap path.

## What It Owns

- telemetry runtime mode selection:
  - `disabled`
  - `direct_otlp`
  - `collector_gateway`
- telemetry profile selection:
  - `balanced`
  - `cost`
  - `debug`
- shared resource identity labels:
  - service name
  - service version
  - environment
  - runtime mode
  - telemetry profile
- exporter and provider initialization for traces, metrics, and logs
- one runtime handle with startup metadata and shutdown behavior

## What It Does Not Own Yet

- full endpoint, database, or business instrumentation
- final Grafana budget policy enforcement
- frontend or browser telemetry
- backend-worker adoption

## Initialization Pattern

Backend services build a `backendobs.Config`, call `backendobs.Init(...)`, log
metadata from the returned runtime, and defer `Runtime.Shutdown(...)` during
process teardown.

The package requires the OTLP endpoint plus Grafana OTLP token ingredients
whenever telemetry mode is `direct_otlp` or `collector_gateway`.

## Shared Runtime Contract

- `ServiceName` identifies the backend service using the runtime.
- `ServiceVersion` defaults to `dev` if the caller does not supply one.
- `Environment` identifies the deployment environment or local runtime.
- `Mode` selects the export path.
- `Profile` defaults to `balanced` and exists as the Phase 2 hook point for the
  later telemetry budget policy.
- `OTLPEndpoint` identifies the Grafana Cloud OTLP gateway endpoint.
- `GrafanaCloudInstanceID` identifies the Grafana stack instance used in the
  Basic auth payload.
- `GrafanaOTLPIngestToken` is the secret token read from GSM for telemetry
  export.

The package composes the OTLP `Authorization` header at runtime from
`GrafanaCloudInstanceID:GrafanaOTLPIngestToken` and keeps that composition out
of application startup code.

## Startup Diagnostics

Services should log the runtime metadata after initialization, including:

- service name
- service version
- environment
- telemetry mode
- telemetry profile

That keeps Phase 2 startup transparent without overstating the depth of current
instrumentation.
