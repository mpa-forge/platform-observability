# backend-observability-runtime Specification

## Purpose

Define the canonical shared backend observability runtime contract for
platform services, including startup configuration, runtime metadata, and
lifecycle-safe shutdown.

## Requirements

### Requirement: Backend services use one shared runtime contract

The shared backend observability package SHALL provide one initialization
contract that backend services use during startup to configure telemetry mode,
OTLP connection settings, service identity, and telemetry profile.
It SHALL avoid embedding provider-specific wiring in each service.

#### Scenario: Disabled mode keeps service startup simple

- **WHEN** a backend service initializes the shared observability runtime with
  telemetry mode `disabled`
- **THEN** the package returns a valid runtime handle that reports telemetry as
  disabled and does not require OTLP exporter credentials

#### Scenario: Enabled modes require explicit exporter settings

- **WHEN** a backend service initializes the shared observability runtime with
  telemetry mode `direct_otlp` or `collector_gateway`
- **THEN** the package MUST require an OTLP endpoint, Grafana Cloud instance
  ID, and Grafana OTLP ingest token in the shared config contract before
  initialization succeeds

#### Scenario: OTLP auth headers are composed inside the shared package

- **WHEN** a backend service provides the Grafana Cloud instance ID and ingest
  token to the shared runtime
- **THEN** the package MUST compose the OTLP Basic auth header internally
  instead of requiring services to provide prebuilt header strings

### Requirement: Shared runtime exposes consistent backend identity metadata

The shared backend observability package SHALL normalize and expose the backend
service identity needed by later traces, metrics, and log exports, including
service name, service version, deployment environment, runtime mode, and
telemetry profile.

#### Scenario: Startup metadata includes common backend labels

- **WHEN** a backend service initializes the shared observability runtime
  successfully
- **THEN** the resulting runtime metadata MUST include the configured service
  name, service version, environment, runtime mode, and telemetry profile

#### Scenario: Resource metadata stays mode-independent

- **WHEN** two backend services use different runtime modes but the same service
  identity inputs
- **THEN** the shared package MUST preserve the same resource-label contract
  regardless of whether export happens through `direct_otlp` or
  `collector_gateway`

### Requirement: Shared runtime supports lifecycle-safe startup and shutdown

The shared backend observability package SHALL return a lifecycle handle that
backend services can close during shutdown so exporter and provider cleanup
remains centralized and future instrumentation does not need service-specific
teardown paths.

#### Scenario: Consumer can defer observability shutdown safely

- **WHEN** a backend service starts successfully through the shared package
- **THEN** the service MUST receive a shutdown function or runtime handle it can
  call exactly once during process shutdown

#### Scenario: Startup diagnostics surface runtime mode and profile

- **WHEN** a backend service logs its startup state after shared observability
  initialization
- **THEN** the shared runtime metadata MUST make the active telemetry mode and
  `OBS_TELEMETRY_PROFILE` available for those diagnostics
