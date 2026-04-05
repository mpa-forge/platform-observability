# backend-http-observability Specification

## Purpose

Define the canonical shared backend HTTP observability helper contract for
platform services, including inbound HTTP middleware, normalized request
labels, trace correlation, and the ergonomic `backendobs.Runtime` facade used
by backend consumers.

## Requirements

### Requirement: Shared package provides reusable inbound HTTP observability helpers

The shared backend observability module SHALL provide reusable helper APIs for
inbound HTTP server instrumentation that backend services can adopt without
re-implementing exporter setup, propagator usage, or request telemetry
boilerplate in each service repository.

#### Scenario: Service can instrument inbound requests through shared helpers

- **WHEN** a backend service uses the shared inbound HTTP observability helpers
- **THEN** the service receives reusable instrumentation behavior for request
  tracing and metrics on top of the existing shared backend runtime

#### Scenario: Shared helpers remain optional when telemetry is disabled

- **WHEN** a backend service runs with telemetry disabled
- **THEN** the shared inbound HTTP helper path does not require exporter
  credentials and does not prevent the service from handling requests normally

### Requirement: Shared HTTP helpers enforce normalized request labels and correlation hooks

The shared inbound HTTP observability helpers SHALL support normalized route or
procedure identifiers for request telemetry and SHALL expose trace-correlation
data that backend services can attach to their structured request logs. The
shared contract MUST avoid high-cardinality metric dimensions such as raw paths
or unique request identifiers.

#### Scenario: Service records metrics with normalized route labels

- **WHEN** a backend service instruments a request through the shared helpers
- **THEN** the helper contract records request telemetry using normalized route
  or procedure identifiers rather than raw URL paths

#### Scenario: Service can extract trace correlation for request logs

- **WHEN** a backend service emits a structured request log after using the
  shared inbound HTTP observability helpers
- **THEN** the shared package makes the active trace correlation fields
  available so the log can be tied back to the request trace

### Requirement: Shared package exposes an ergonomic backend observability facade

The shared backend observability package SHALL expose a small runtime helper
surface for common backend-service observability operations, including inbound
HTTP middleware, manual span creation, simple metric recording, propagation,
and log-correlation extraction. Backend services MUST be able to use these
helpers without constructing raw OTEL providers for common cases.

#### Scenario: Service records an application metric without manual instrument setup

- **WHEN** a backend service needs to record a simple count or duration metric
  inside request or business logic
- **THEN** the shared package provides a helper API that records the metric
  without requiring the service to build and cache OTEL instruments itself

#### Scenario: Service creates child spans through the shared runtime

- **WHEN** a backend service needs a child span inside a request flow
- **THEN** the shared package provides a helper API that starts the span from
  the active context so trace identity and propagation stay consistent

#### Scenario: Service gets correlation fields from active context

- **WHEN** a backend service emits a structured log inside an active request or
  span context
- **THEN** the shared package exposes correlation fields derived from that
  context instead of requiring the service to mint trace identifiers manually
