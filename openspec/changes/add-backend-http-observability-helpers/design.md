## Context

`platform-observability` currently provides one reusable backend runtime package
that owns OTLP exporter setup, resource labels, propagators, and shutdown
behavior. That is enough for startup consistency, but it leaves each backend
service to invent its own request instrumentation once Phase 3 observability
work begins.

`backend-api` is the first concrete consumer that needs inbound HTTP and
Connect-aware telemetry. If the reusable layer is implemented directly in
`backend-api`, later services will either copy those patterns or force a rushed
extraction after the fact. This repo is the right place to define the shared
package contract first and let service repos focus on local integration.

## Goals / Non-Goals

**Goals:**

- Provide reusable helper APIs for inbound backend HTTP observability on top of
  the existing `backendobs` runtime.
- Standardize server-span creation, HTTP request metrics, route normalization,
  and trace or span correlation fields for structured request logs.
- Make the common API surface simple enough that backend services can do most
  observability work through `backendobs` helpers instead of raw OTEL setup.
- Keep the helper APIs provider-agnostic from the service point of view so
  consumers still only depend on the shared runtime mode and profile contract.
- Make the first consumer integration in `backend-api` straightforward without
  baking API-specific business logic into the shared package.

**Non-Goals:**

- Owning application-specific route registration, auth behavior, or handler code
- Adding frontend observability or worker-specific runtime behavior
- Replacing service-local logs with a fully shared logging framework
- Designing every possible Connect abstraction before the first consumer proves
  what should be shared

## Decisions

### Extend `backendobs` with reusable HTTP-server instrumentation instead of only startup primitives

The shared package should evolve from startup-only ownership to include the
common inbound-server observability behaviors backend services need. This keeps
trace, metric, and correlation semantics close to the same module that already
owns providers, propagators, and resource identity.

Alternative considered: keep `platform-observability` startup-only and let
`backend-api` implement request instrumentation locally. This was rejected
because it would set the wrong reuse boundary for future services.

### Expose a small `Runtime` facade for the common path instead of raw provider access

The main consumer-facing API should stay centered on the existing
`backendobs.Runtime` type. Instead of forcing services to work with raw OTEL
tracers, meters, propagators, and span-context extraction directly, the package
should add a small facade with a few high-value operations that cover most
backend needs:

```go
type HTTPMiddlewareConfig struct {
    Operation   string
    RouteLabel  func(*http.Request) string
    SpanName    func(*http.Request) string
    Attributes  func(*http.Request) []attribute.KeyValue
}

func (r *Runtime) Middleware(cfg HTTPMiddlewareConfig) func(http.Handler) http.Handler
func (r *Runtime) StartSpan(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span)
func (r *Runtime) RecordError(ctx context.Context, err error, attrs ...attribute.KeyValue)
func (r *Runtime) Count(ctx context.Context, name string, value int64, attrs ...attribute.KeyValue) error
func (r *Runtime) ObserveDuration(ctx context.Context, name string, value time.Duration, attrs ...attribute.KeyValue) error
func (r *Runtime) CorrelationAttrs(ctx context.Context) []slog.Attr
func (r *Runtime) Inject(ctx context.Context, carrier propagation.TextMapCarrier)
func (r *Runtime) Extract(ctx context.Context, carrier propagation.TextMapCarrier) context.Context
```

This keeps the package simple to adopt while still allowing advanced consumers
to reach lower-level OTEL APIs later if needed.

Alternative considered: expose only raw tracer and meter providers and let
every service build its own wrappers. This was rejected because it keeps the
boilerplate burden in every consumer repo.

### Keep the shared API generic around `net/http` and route attributes

The helper APIs should target generic Go backend server flows built on
`net/http`, with extension points for route templates, status mapping, and log
correlation fields. `backend-api` can then adapt those helpers to its `chi` and
Connect stack without requiring a framework-specific shared package on day one.

Alternative considered: ship a `chi`-only or Connect-only helper surface
immediately. This was rejected because the shared repo should maximize reuse
across backend services and frameworks.

### Make route normalization and low-cardinality labeling part of the shared contract

The shared helpers should make the safe telemetry path the default by expecting
normalized route or procedure identifiers instead of raw URL paths. That keeps
the package aligned with the telemetry budget profile rules and reduces the
chance that service repos accidentally create high-cardinality metrics.

Alternative considered: let each service decide its own metric labels. This was
rejected because it would undermine the reason to centralize the helper layer.

### Treat log correlation as a helper, not a mandatory logging abstraction

The shared package should expose trace or span correlation extraction utilities
or hooks that services can add to their existing structured logs. It should not
own all logging output or force a new logger type on consumers.

Alternative considered: add a fully shared logger wrapper. This was rejected
because it adds more migration surface than this phase needs.

### Prefer active-context helpers over manual trace-id generation

Services should normally create trace identity by starting or continuing spans
through the runtime and should derive correlation fields from the active
context. The shared package should not make `NewTraceID()` or similar manual
ID-minting helpers a primary API because that encourages correlation outside
the normal tracing flow.

Alternative considered: add standalone helpers for generating trace IDs and
expect services to stitch correlation together manually. This was rejected
because it bypasses propagation and would create inconsistent telemetry.

### Use convenience metric-recording helpers first, with cached instruments underneath

The common service experience should be `Count(...)` and
`ObserveDuration(...)`, not repeated instrument construction in application
code. `backendobs` can cache the underlying OTEL counters and histograms by
name internally so services get a simple API without paying repeated setup
costs.

Alternative considered: only expose `CreateMetric(...)`-style methods. This
was rejected because it pushes lifecycle and caching concerns back into every
consumer.

## Risks / Trade-offs

- [Shared helper API is too generic to be pleasant for `backend-api`] ->
  Design around the concrete first consumer and keep the extension points small
  and explicit.
- [The facade grows into an oversized grab bag] -> Keep only the highest-value
  helpers in the first iteration: middleware, spans, count or duration metrics,
  propagation, and correlation attrs.
- [Shared helper API is too API-specific for later services] -> Center the
  contract on `net/http`, normalized route labels, and correlation extraction
  rather than Connect business semantics.
- [Services can still misuse labels] -> Make normalized route identifiers part
  of the documented helper contract and cover them with tests.
- [The first consumer needs Connect-specific enrichment beyond the shared API] ->
  Allow service-local enrichment while keeping server-span creation and base
  HTTP metrics in the shared package.

## Migration Plan

1. Add the reusable helper APIs, tests, and docs in `platform-observability`.
2. Update `backend-api` to consume those helpers for inbound request
   instrumentation.
3. Validate the shared package locally, then validate the consumer integration
   in `backend-api`.
4. If adoption issues appear, keep the shared startup runtime intact and narrow
   or revise only the new helper surface.

## Open Questions

- During implementation, confirm whether Connect procedure enrichment belongs in
  a small optional helper inside this repo or remains service-local in
  `backend-api` after the HTTP helper layer is in place.
- During implementation, decide whether a small typed metric-handle API is
  still needed after the `Count(...)` and `ObserveDuration(...)` facade exists,
  or whether that can wait for a second consumer.
