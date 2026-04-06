# Backend Observability Runtime

## Purpose

`backendobs` provides the shared backend observability startup contract and the
first reusable backend-service helper facade for the platform blueprint.
Phase 2 used it to stop `backend-api` from owning its own telemetry bootstrap
path. Phase 3 expands it so backend services can also instrument inbound HTTP
requests, child spans, simple metrics, and trace-correlated logs without
working directly with raw OTEL providers for the common path.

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
- reusable helper methods for:
  - inbound HTTP middleware
  - child span creation
  - error recording on the active span
  - simple counter and duration metric recording
  - trace-correlation fields for structured logs
  - optional propagation helpers for non-standard boundaries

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
- `Profile` defaults to `balanced` and now resolves into a concrete Phase 3
  telemetry budget policy.
- `OTLPEndpoint` identifies the Grafana Cloud OTLP gateway endpoint.
- `GrafanaCloudInstanceID` identifies the Grafana stack instance used in the
  Basic auth payload.
- `GrafanaOTLPIngestToken` is the secret token read from GSM for telemetry
  export.

The package composes the OTLP `Authorization` header at runtime from
`GrafanaCloudInstanceID:GrafanaOTLPIngestToken` and keeps that composition out
of application startup code.

## Profile Policy

The runtime resolves `OBS_TELEMETRY_PROFILE` into one policy object that backend
services can inspect through `Runtime.Policy()` for startup diagnostics and
tests.

Current direct-mode behavior:

- `balanced`
  - base trace sampling: `rc=25%`, `prod=5%`
  - logs keep `INFO` and above when OTEL log records are emitted
  - request-duration metrics stay fully enabled
- `cost`
  - base trace sampling: `rc=10%`, `prod=2%`
  - logs keep `WARN` and above when OTEL log records are emitted
  - successful request-duration metrics are reduced at the shared helper layer
- `debug`
  - traces are exported at full rate
  - logs keep `TRACE` and above
  - request-duration metrics stay fully enabled

Across all profiles, the runtime force-exports traces for:

- spans with error status
- spans whose duration reaches the initial high-latency threshold of `1s`
- spans marked with `backendobs.ForceSampleAttributes(...)`

## Facade Methods

The common helper surface currently centers on the returned `Runtime`:

- `Middleware(...)`: start or continue inbound server spans and record baseline
  request metrics
- `StartSpan(...)`: create child spans from an active context
- `RecordError(...)`: mark the active span as failed and record an exception
- `Count(...)`: increment a named counter without manual instrument setup
- `ObserveDuration(...)`: record a named duration histogram in seconds
- `CorrelationAttrs(...)`: derive `slog`-ready trace correlation fields from
  the active context
- `Inject(...)` / `Extract(...)`: optional propagation helpers for outbound or
  non-standard boundaries

Most services should mainly use `Middleware(...)`, `StartSpan(...)`,
`Count(...)`, `ObserveDuration(...)`, and `CorrelationAttrs(...)`.

## Usage

### Startup

```go
obsRuntime, err := backendobs.Init(ctx, backendobs.Config{
    ServiceName:            "backend-api",
    ServiceVersion:         buildVersion(),
    Environment:            cfg.AppEnv,
    Mode:                   backendobs.Mode(cfg.Telemetry.Mode),
    Profile:                backendobs.Profile(cfg.Telemetry.Profile),
    OTLPEndpoint:           cfg.Telemetry.OTLPEndpoint.String(),
    GrafanaCloudInstanceID: cfg.Telemetry.InstanceID,
    GrafanaOTLPIngestToken: cfg.Telemetry.IngestToken,
})
if err != nil {
    return err
}
defer obsRuntime.Shutdown(ctx)
```

### `Middleware(...)`

```go
router.Use(obsRuntime.Middleware(backendobs.HTTPMiddlewareConfig{
    Operation: "http.server",
    RouteLabel: func(r *http.Request) string {
        return chi.RouteContext(r.Context()).RoutePattern()
    },
    SpanName: func(r *http.Request) string {
        route := chi.RouteContext(r.Context()).RoutePattern()
        return r.Method + " " + route
    },
}))
```

This middleware:

- continues the inbound trace if the request already carries trace headers
- creates one inbound server span when telemetry is enabled
- records baseline request count and duration metrics
- uses the normalized route label instead of the raw URL path

### `StartSpan(...)`

```go
func loadProfile(ctx context.Context, obsRuntime *backendobs.Runtime) error {
    ctx, span := obsRuntime.StartSpan(ctx, "profile.load")
    defer span.End()

    // database or service work here
    return nil
}
```

### `Count(...)`

```go
_ = obsRuntime.Count(
    ctx,
    "user.profile.ensure.count",
    1,
    attribute.String("result", "created"),
)
```

### `ObserveDuration(...)`

```go
startedAt := time.Now()
// work here
_ = obsRuntime.ObserveDuration(
    ctx,
    "user.profile.ensure.duration",
    time.Since(startedAt),
    attribute.String("result", "created"),
)
```

### `CorrelationAttrs(...)`

```go
logger.Info(
    "http request completed",
    append([]slog.Attr{
        slog.String("method", r.Method),
        slog.Int("status", statusCode),
    }, obsRuntime.CorrelationAttrs(r.Context())...)...,
)
```

When a request is running inside an active span, `CorrelationAttrs(...)`
returns `trace_id`, `span_id`, and `trace_sampled`.

### `Inject(...)` and `Extract(...)`

Most HTTP services do not need to call `Extract(...)` directly because the
shared middleware already does that for normal inbound requests.

These helpers are mainly for lower-level cases such as:

- writing trace headers onto outbound HTTP requests
- reading trace context from non-standard carriers
- custom server or worker boundaries that do not already go through the shared
  middleware

## Startup Diagnostics

Services should log the runtime metadata after initialization, including:

- service name
- service version
- environment
- telemetry mode
- telemetry profile
- trace sample ratio
- high-latency threshold

That keeps runtime startup transparent while the request-level helper facade
stays reusable across backend services.
