package backendobs

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/metric/metricdata/metricdatatest"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	traceapi "go.opentelemetry.io/otel/trace"
)

func TestInitDisabledModeDefaultsProfileAndVersion(t *testing.T) {
	runtime, err := Init(context.Background(), Config{
		ServiceName: "backend-api",
		Environment: "local",
		Mode:        ModeDisabled,
	})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer func() {
		if err := runtime.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown() error = %v", err)
		}
	}()

	metadata := runtime.Metadata()
	if metadata.ServiceName != "backend-api" {
		t.Fatalf("ServiceName = %q, want %q", metadata.ServiceName, "backend-api")
	}
	if metadata.ServiceVersion != "dev" {
		t.Fatalf("ServiceVersion = %q, want %q", metadata.ServiceVersion, "dev")
	}
	if metadata.Profile != ProfileBalanced {
		t.Fatalf("Profile = %q, want %q", metadata.Profile, ProfileBalanced)
	}
}

func TestInitEnabledModeRequiresExporterSettings(t *testing.T) {
	_, err := Init(context.Background(), Config{
		ServiceName: "backend-api",
		Environment: "rc",
		Mode:        ModeDirectOTLP,
		Profile:     ProfileBalanced,
	})
	if err == nil {
		t.Fatal("Init() error = nil, want validation error")
	}

	message := err.Error()
	for _, want := range []string{
		"OTLP endpoint cannot be empty",
		"Grafana Cloud instance ID cannot be empty",
		"Grafana OTLP ingest token cannot be empty",
	} {
		if !strings.Contains(message, want) {
			t.Fatalf("Init() error = %q, want substring %q", message, want)
		}
	}
}

func TestInitEnabledModeReturnsRuntimeMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	runtime, err := Init(context.Background(), Config{
		ServiceName:            "backend-api",
		ServiceVersion:         "1.2.3",
		Environment:            "rc",
		Mode:                   ModeCollectorGateway,
		Profile:                ProfileCost,
		OTLPEndpoint:           server.URL,
		GrafanaCloudInstanceID: "1546554",
		GrafanaOTLPIngestToken: "secret-token",
	})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer func() {
		if err := runtime.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown() error = %v", err)
		}
	}()

	metadata := runtime.Metadata()
	if metadata.Mode != ModeCollectorGateway {
		t.Fatalf("Mode = %q, want %q", metadata.Mode, ModeCollectorGateway)
	}
	if metadata.Profile != ProfileCost {
		t.Fatalf("Profile = %q, want %q", metadata.Profile, ProfileCost)
	}
	if metadata.ServiceVersion != "1.2.3" {
		t.Fatalf("ServiceVersion = %q, want %q", metadata.ServiceVersion, "1.2.3")
	}
}

func TestComposeGrafanaOTLPHeadersUsesBasicAuth(t *testing.T) {
	headers := composeGrafanaOTLPHeaders("1546554", "token-value")
	if got := headers["Authorization"]; got != "Basic MTU0NjU1NDp0b2tlbi12YWx1ZQ==" {
		t.Fatalf("Authorization header = %q, want Basic auth payload", got)
	}
}

func TestMiddlewareCreatesServerSpanAndNormalizedMetrics(t *testing.T) {
	runtime, spanRecorder, reader := newTestRuntime(t)

	handler := runtime.Middleware(HTTPMiddlewareConfig{
		Operation: "http.server",
		RouteLabel: func(r *http.Request) string {
			return "/widgets/:id"
		},
		Attributes: func(r *http.Request) []attribute.KeyValue {
			return []attribute.KeyValue{attribute.String("app.layer", "edge")}
		},
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))

	req := httptest.NewRequest(http.MethodPost, "http://example.com/widgets/42", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusCreated {
		t.Fatalf("status code = %d, want %d", recorder.Code, http.StatusCreated)
	}

	spans := spanRecorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("ended spans = %d, want 1", len(spans))
	}
	if got := spans[0].Name(); got != "POST /widgets/:id" {
		t.Fatalf("span name = %q, want %q", got, "POST /widgets/:id")
	}
	assertSpanAttributes(t, spans[0], []attribute.KeyValue{
		attribute.String("http.request.method", http.MethodPost),
		attribute.String("http.route", "/widgets/:id"),
		attribute.Int("http.response.status_code", http.StatusCreated),
		attribute.String("http.response.status_class", "2xx"),
		attribute.String("app.layer", "edge"),
	})

	rm := collectMetrics(t, reader)
	countMetric := findMetric(t, rm, httpRequestCountMetric)
	if sum, ok := countMetric.Data.(metricdata.Sum[int64]); !ok || len(sum.DataPoints) != 1 || sum.DataPoints[0].Value != 1 {
		t.Fatalf("request count metric = %#v, want one int64 sum datapoint with value 1", countMetric.Data)
	}
	if !metricdatatest.AssertHasAttributes(t, countMetric,
		attribute.String("http.request.method", http.MethodPost),
		attribute.String("http.route", "/widgets/:id"),
		attribute.Int("http.response.status_code", http.StatusCreated),
		attribute.String("http.response.status_class", "2xx"),
	) {
		t.Fatal("request count metric missing expected normalized attributes")
	}

	durationMetric := findMetric(t, rm, httpRequestDurationMetric)
	if _, ok := durationMetric.Data.(metricdata.Histogram[float64]); !ok {
		t.Fatalf("request duration metric = %#v, want float64 histogram", durationMetric.Data)
	}
	if !metricdatatest.AssertHasAttributes(t, durationMetric,
		attribute.String("http.request.method", http.MethodPost),
		attribute.String("http.route", "/widgets/:id"),
		attribute.Int("http.response.status_code", http.StatusCreated),
		attribute.String("http.response.status_class", "2xx"),
	) {
		t.Fatal("request duration metric missing expected normalized attributes")
	}
}

func TestRuntimeFacadeSupportsSpanMetricsCorrelationAndPropagation(t *testing.T) {
	runtime, spanRecorder, reader := newTestRuntime(t)

	ctx, span := runtime.StartSpan(context.Background(), "custom-operation", attribute.String("component", "test"))
	runtime.RecordError(ctx, errors.New("boom"), attribute.String("error.category", "forced"))
	if err := runtime.Count(ctx, "custom.count", 5, attribute.String("kind", "example")); err != nil {
		t.Fatalf("Count() error = %v", err)
	}
	if err := runtime.ObserveDuration(ctx, "custom.duration", 150*time.Millisecond, attribute.String("kind", "example")); err != nil {
		t.Fatalf("ObserveDuration() error = %v", err)
	}

	correlation := runtime.CorrelationAttrs(ctx)
	if len(correlation) != 3 {
		t.Fatalf("CorrelationAttrs length = %d, want 3", len(correlation))
	}
	if got := correlation[0].Value.String(); got != span.SpanContext().TraceID().String() {
		t.Fatalf("trace_id correlation attr = %q, want %q", got, span.SpanContext().TraceID().String())
	}
	if got := correlation[1].Value.String(); got != span.SpanContext().SpanID().String() {
		t.Fatalf("span_id correlation attr = %q, want %q", got, span.SpanContext().SpanID().String())
	}

	headers := http.Header{}
	runtime.Inject(ctx, propagationCarrier(headers))
	extracted := runtime.Extract(context.Background(), propagationCarrier(headers))
	extractedSpanContext := traceapi.SpanContextFromContext(extracted)
	if extractedSpanContext.TraceID() != span.SpanContext().TraceID() {
		t.Fatalf("extracted trace id = %s, want %s", extractedSpanContext.TraceID(), span.SpanContext().TraceID())
	}

	span.End()

	spans := spanRecorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("ended spans = %d, want 1", len(spans))
	}
	if got := spans[0].Status().Code; got != codes.Error {
		t.Fatalf("span status code = %v, want %v", got, codes.Error)
	}
	assertSpanAttributes(t, spans[0], []attribute.KeyValue{
		attribute.String("component", "test"),
		attribute.String("error.category", "forced"),
	})

	rm := collectMetrics(t, reader)
	countMetric := findMetric(t, rm, "custom.count")
	if sum, ok := countMetric.Data.(metricdata.Sum[int64]); !ok || len(sum.DataPoints) != 1 || sum.DataPoints[0].Value != 5 {
		t.Fatalf("custom count metric = %#v, want int64 sum datapoint value 5", countMetric.Data)
	}

	durationMetric := findMetric(t, rm, "custom.duration")
	if !metricdatatest.AssertHasAttributes(t, durationMetric, attribute.String("kind", "example")) {
		t.Fatal("custom duration metric missing expected attributes")
	}
}

func TestDisabledRuntimeMiddlewareHandlesRequests(t *testing.T) {
	runtime, err := Init(context.Background(), Config{
		ServiceName: "backend-api",
		Environment: "local",
		Mode:        ModeDisabled,
	})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}

	handler := runtime.Middleware(HTTPMiddlewareConfig{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "http://example.com/healthz", nil))
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("status code = %d, want %d", recorder.Code, http.StatusNoContent)
	}
}

func newTestRuntime(t *testing.T) (*Runtime, *tracetest.SpanRecorder, *sdkmetric.ManualReader) {
	t.Helper()

	spanRecorder := tracetest.NewSpanRecorder()
	traceProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder))
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	runtime := newRuntime(
		Metadata{
			ServiceName:    "backend-api",
			ServiceVersion: "dev",
			Environment:    "test",
			Mode:           ModeDirectOTLP,
			Profile:        ProfileBalanced,
		},
		traceProvider,
		meterProvider,
		propagation.TraceContext{},
	)

	t.Cleanup(func() {
		_ = traceProvider.Shutdown(context.Background())
		_ = meterProvider.Shutdown(context.Background())
	})

	return runtime, spanRecorder, reader
}

func collectMetrics(t *testing.T, reader *sdkmetric.ManualReader) metricdata.ResourceMetrics {
	t.Helper()

	var metrics metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &metrics); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	return metrics
}

func findMetric(t *testing.T, metrics metricdata.ResourceMetrics, name string) metricdata.Metrics {
	t.Helper()

	for _, scopeMetrics := range metrics.ScopeMetrics {
		for _, metric := range scopeMetrics.Metrics {
			if metric.Name == name {
				return metric
			}
		}
	}

	t.Fatalf("metric %q not found", name)
	return metricdata.Metrics{}
}

func assertSpanAttributes(t *testing.T, span sdktrace.ReadOnlySpan, want []attribute.KeyValue) {
	t.Helper()

	attrs := map[attribute.Key]attribute.Value{}
	for _, attr := range span.Attributes() {
		attrs[attr.Key] = attr.Value
	}

	for _, attr := range want {
		got, ok := attrs[attr.Key]
		if !ok {
			t.Fatalf("span missing attribute %q", attr.Key)
		}
		if got.AsInterface() != attr.Value.AsInterface() {
			t.Fatalf("span attribute %q = %#v, want %#v", attr.Key, got.AsInterface(), attr.Value.AsInterface())
		}
	}
}

type propagationCarrier http.Header

func (c propagationCarrier) Get(key string) string {
	return http.Header(c).Get(key)
}

func (c propagationCarrier) Set(key, value string) {
	http.Header(c).Set(key, value)
}

func (c propagationCarrier) Keys() []string {
	keys := make([]string, 0, len(c))
	for key := range c {
		keys = append(keys, key)
	}
	return keys
}
