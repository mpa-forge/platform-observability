## Why

The shared `backendobs` package currently standardizes startup wiring for
traces, metrics, and logs, but it does not yet provide reusable request-level
instrumentation helpers. `backend-api` is the first service that needs inbound
HTTP and Connect telemetry, and that reusable logic should live in
`platform-observability` so later backend services do not re-implement the same
middleware, propagation, and correlation patterns.

## What Changes

- Add reusable backend HTTP observability helpers on top of the existing
  `backendobs` runtime contract.
- Define shared behavior for inbound server spans, HTTP request metrics, route
  normalization, and request-to-log trace correlation.
- Define an ergonomic `backendobs` helper surface for HTTP middleware, manual
  spans, metric recording, propagation, and correlation fields so backend
  services do not need to work directly with raw OTEL providers for common
  cases.
- Add tests and package documentation for the shared helper APIs so consuming
  services can adopt them without duplicating OTEL wiring.

## Capabilities

### New Capabilities

- `backend-http-observability`: reusable backend server instrumentation helpers
  for inbound HTTP request tracing, metrics, route labeling, and correlation.

### Modified Capabilities

None.

## Impact

- Shared observability package APIs in `backendobs`
- Shared package tests and docs in `platform-observability`
- Downstream backend services, starting with `backend-api`, that consume the
  helper APIs for request-level observability
