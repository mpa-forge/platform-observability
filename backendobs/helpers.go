package backendobs

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	metricapi "go.opentelemetry.io/otel/metric"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	traceapi "go.opentelemetry.io/otel/trace"
	nooptrace "go.opentelemetry.io/otel/trace/noop"
)

const (
	httpRequestCountMetric    = "http.server.request.count"
	httpRequestDurationMetric = "http.server.request.duration"
)

// HTTPMiddlewareConfig configures the shared inbound HTTP observability middleware.
type HTTPMiddlewareConfig struct {
	Operation  string
	RouteLabel func(*http.Request) string
	SpanName   func(*http.Request) string
	Attributes func(*http.Request) []attribute.KeyValue
}

// Middleware returns an HTTP middleware that starts or continues an inbound server span
// and records baseline request metrics using normalized route labels.
func (r *Runtime) Middleware(cfg HTTPMiddlewareConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if next == nil {
			next = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
		}

		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			startedAt := time.Now()
			ctx := r.Extract(req.Context(), propagation.HeaderCarrier(req.Header))
			req = req.WithContext(ctx)

			routeLabel := normalizedRouteLabel(req, cfg.RouteLabel)
			spanName := normalizedSpanName(req, routeLabel, cfg)
			baseAttrs := buildHTTPAttrs(req, routeLabel, cfg)
			ctx, span := runtimeTracer(r).Start(
				req.Context(),
				spanName,
				traceapi.WithSpanKind(traceapi.SpanKindServer),
				traceapi.WithAttributes(baseAttrs...),
			)
			req = req.WithContext(ctx)

			writer := &statusCapturingResponseWriter{ResponseWriter: w}
			next.ServeHTTP(writer, req)

			statusCode := writer.StatusCode()
			duration := time.Since(startedAt)
			metricAttrs := append(baseAttrs,
				attribute.Int("http.response.status_code", statusCode),
				attribute.String("http.response.status_class", statusClass(statusCode)),
			)
			span.SetAttributes(metricAttrs[len(baseAttrs):]...)
			if statusCode >= http.StatusInternalServerError {
				span.SetAttributes(forceSampleReasonAttrKey.String("http_error"))
			}
			if threshold := r.Policy().HighLatencyThreshold; threshold > 0 && duration >= threshold {
				span.SetAttributes(forceSampleReasonAttrKey.String("high_latency"))
			}
			if statusCode >= http.StatusInternalServerError {
				span.SetStatus(codes.Error, http.StatusText(statusCode))
			}
			span.End()

			_ = r.Count(ctx, httpRequestCountMetric, 1, metricAttrs...)
			_ = r.ObserveDuration(ctx, httpRequestDurationMetric, duration, metricAttrs...)
		})
	}
}

// StartSpan creates a child span from ctx and returns the updated context and span.
func (r *Runtime) StartSpan(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, traceapi.Span) {
	return runtimeTracer(r).Start(ctx, name, traceapi.WithAttributes(attrs...))
}

// RecordError records err on the active span in ctx and marks the span as failed.
func (r *Runtime) RecordError(ctx context.Context, err error, attrs ...attribute.KeyValue) {
	if err == nil {
		return
	}

	span := traceapi.SpanFromContext(ctx)
	if !span.SpanContext().IsValid() {
		return
	}
	if len(attrs) > 0 {
		span.SetAttributes(attrs...)
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
}

// Count records an int64 counter measurement using a cached instrument by name.
func (r *Runtime) Count(ctx context.Context, name string, value int64, attrs ...attribute.KeyValue) error {
	if r == nil {
		return nil
	}

	counter, err := r.counter(name)
	if err != nil {
		return err
	}

	counter.Add(ctx, value, metricapi.WithAttributes(attrs...))
	return nil
}

// ObserveDuration records a duration histogram measurement in seconds.
func (r *Runtime) ObserveDuration(ctx context.Context, name string, value time.Duration, attrs ...attribute.KeyValue) error {
	if r == nil {
		return nil
	}
	if !shouldKeepDurationMetric(name, attrs, r.Policy()) {
		return nil
	}

	histogram, err := r.durationHistogram(name)
	if err != nil {
		return err
	}

	histogram.Record(ctx, value.Seconds(), metricapi.WithAttributes(attrs...))
	return nil
}

// CorrelationAttrs returns trace correlation fields derived from the active context.
func (r *Runtime) CorrelationAttrs(ctx context.Context) []slog.Attr {
	spanCtx := traceapi.SpanFromContext(ctx).SpanContext()
	if !spanCtx.IsValid() {
		return nil
	}

	return []slog.Attr{
		slog.String("trace_id", spanCtx.TraceID().String()),
		slog.String("span_id", spanCtx.SpanID().String()),
		slog.Bool("trace_sampled", spanCtx.IsSampled()),
	}
}

// Inject writes the active trace context into carrier.
func (r *Runtime) Inject(ctx context.Context, carrier propagation.TextMapCarrier) {
	if carrier == nil {
		return
	}

	runtimePropagator(r).Inject(ctx, carrier)
}

// Extract reads any incoming trace context from carrier into ctx.
func (r *Runtime) Extract(ctx context.Context, carrier propagation.TextMapCarrier) context.Context {
	if carrier == nil {
		return ctx
	}

	return runtimePropagator(r).Extract(ctx, carrier)
}

func (r *Runtime) counter(name string) (metricapi.Int64Counter, error) {
	r.instrumentMu.Lock()
	defer r.instrumentMu.Unlock()

	if counter, ok := r.counters[name]; ok {
		return counter, nil
	}

	counter, err := runtimeMeter(r).Int64Counter(name)
	if err != nil {
		return nil, err
	}
	r.counters[name] = counter
	return counter, nil
}

func (r *Runtime) durationHistogram(name string) (metricapi.Float64Histogram, error) {
	r.instrumentMu.Lock()
	defer r.instrumentMu.Unlock()

	if histogram, ok := r.histograms[name]; ok {
		return histogram, nil
	}

	histogram, err := runtimeMeter(r).Float64Histogram(name, metricapi.WithUnit("s"))
	if err != nil {
		return nil, err
	}
	r.histograms[name] = histogram
	return histogram, nil
}

func normalizedRouteLabel(req *http.Request, resolve func(*http.Request) string) string {
	if resolve == nil {
		if req.URL == nil || req.URL.Path == "" {
			return "unknown"
		}
		return req.URL.Path
	}

	route := resolve(req)
	if route == "" {
		return "unknown"
	}

	return route
}

func normalizedSpanName(req *http.Request, routeLabel string, cfg HTTPMiddlewareConfig) string {
	if cfg.SpanName != nil {
		if name := cfg.SpanName(req); name != "" {
			return name
		}
	}

	if routeLabel == "unknown" {
		if cfg.Operation != "" {
			return cfg.Operation
		}
		return req.Method
	}

	return req.Method + " " + routeLabel
}

func buildHTTPAttrs(req *http.Request, routeLabel string, cfg HTTPMiddlewareConfig) []attribute.KeyValue {
	attrs := []attribute.KeyValue{
		attribute.String("http.request.method", req.Method),
		attribute.String("http.route", routeLabel),
	}
	if cfg.Operation != "" {
		attrs = append(attrs, attribute.String("backendobs.operation", cfg.Operation))
	}
	if cfg.Attributes != nil {
		attrs = append(attrs, cfg.Attributes(req)...)
	}
	return attrs
}

func statusClass(statusCode int) string {
	if statusCode < 100 || statusCode > 999 {
		return "invalid"
	}

	return strconv.Itoa(statusCode/100) + "xx"
}

func runtimeTracer(r *Runtime) traceapi.Tracer {
	if r == nil || r.tracer == nil {
		return nooptrace.NewTracerProvider().Tracer(instrumentationScope)
	}
	return r.tracer
}

func runtimeMeter(r *Runtime) metricapi.Meter {
	if r == nil || r.meter == nil {
		return noopmetric.NewMeterProvider().Meter(instrumentationScope)
	}
	return r.meter
}

func runtimePropagator(r *Runtime) propagation.TextMapPropagator {
	if r == nil || r.propagator == nil {
		return propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{})
	}
	return r.propagator
}

type statusCapturingResponseWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusCapturingResponseWriter) Header() http.Header {
	return w.ResponseWriter.Header()
}

func (w *statusCapturingResponseWriter) WriteHeader(statusCode int) {
	if w.wroteHeader {
		w.ResponseWriter.WriteHeader(statusCode)
		return
	}

	w.status = statusCode
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(statusCode)
}

func (w *statusCapturingResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

func (w *statusCapturingResponseWriter) ReadFrom(r io.Reader) (int64, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if readerFrom, ok := w.ResponseWriter.(io.ReaderFrom); ok {
		return readerFrom.ReadFrom(r)
	}

	return io.Copy(w.ResponseWriter, r)
}

func (w *statusCapturingResponseWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		if !w.wroteHeader {
			w.WriteHeader(http.StatusOK)
		}
		flusher.Flush()
	}
}

func (w *statusCapturingResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}

	return hijacker.Hijack()
}

func (w *statusCapturingResponseWriter) Push(target string, opts *http.PushOptions) error {
	pusher, ok := w.ResponseWriter.(http.Pusher)
	if !ok {
		return http.ErrNotSupported
	}

	return pusher.Push(target, opts)
}

func (w *statusCapturingResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *statusCapturingResponseWriter) StatusCode() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}
