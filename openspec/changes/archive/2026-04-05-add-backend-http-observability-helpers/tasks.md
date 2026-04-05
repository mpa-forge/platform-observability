## 1. Shared Helper APIs

- [x] 1.1 Design and add reusable inbound HTTP observability helper APIs in
  `backendobs` for server spans, request metrics, and normalized route labels.
- [x] 1.2 Add trace-correlation helper support that backend services can attach
  to their existing structured request logs.
- [x] 1.3 Add the first ergonomic runtime facade methods for middleware, manual
  spans, metric recording, propagation, and correlation extraction.

## 2. Validation And Docs

- [x] 2.1 Add focused tests for enabled and disabled modes, normalized labeling,
  correlation helper behavior, and metric or span facade behavior.
- [x] 2.2 Update package docs with concrete usage examples for
  `Middleware(...)`, `StartSpan(...)`, `Count(...)`,
  `ObserveDuration(...)`, and `CorrelationAttrs(...)`.
