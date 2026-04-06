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
	logapi "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/log/logtest"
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
	if got := runtime.Policy().TraceSampleRatio; got != 1 {
		t.Fatalf("TraceSampleRatio = %v, want 1 for local disabled runtime", got)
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

func TestResolvePolicyUsesLockedEnvironmentRatios(t *testing.T) {
	rcBalanced := resolvePolicy(Metadata{Environment: "rc", Profile: ProfileBalanced})
	if rcBalanced.TraceSampleRatio != 0.25 {
		t.Fatalf("rc balanced ratio = %v, want 0.25", rcBalanced.TraceSampleRatio)
	}

	prodBalanced := resolvePolicy(Metadata{Environment: "prod", Profile: ProfileBalanced})
	if prodBalanced.TraceSampleRatio != 0.05 {
		t.Fatalf("prod balanced ratio = %v, want 0.05", prodBalanced.TraceSampleRatio)
	}

	rcCost := resolvePolicy(Metadata{Environment: "rc", Profile: ProfileCost})
	if rcCost.TraceSampleRatio != 0.10 {
		t.Fatalf("rc cost ratio = %v, want 0.10", rcCost.TraceSampleRatio)
	}
	if !rcCost.DropSuccessfulRequestDurationMetrics {
		t.Fatal("rc cost policy should drop successful request duration metrics")
	}

	debugPolicy := resolvePolicy(Metadata{Environment: "prod", Profile: ProfileDebug})
	if debugPolicy.TraceSampleRatio != 1 {
		t.Fatalf("debug ratio = %v, want 1", debugPolicy.TraceSampleRatio)
	}
	if debugPolicy.LogMinSeverity != logapi.SeverityTrace {
		t.Fatalf("debug log min severity = %v, want %v", debugPolicy.LogMinSeverity, logapi.SeverityTrace)
	}
}

func TestTraceFilteringExporterDropsUnsampledNonForcedTraces(t *testing.T) {
	exporter := &recordingSpanExporter{}
	filter := &traceFilteringExporter{
		next: exporter,
		policy: Policy{
			TraceSampleRatio:     0,
			HighLatencyThreshold: time.Second,
		},
	}

	if err := filter.ExportSpans(context.Background(), []sdktrace.ReadOnlySpan{
		newReadOnlySpan("dropped", 1, nil, 250*time.Millisecond, codes.Unset),
		newReadOnlySpan("forced-error", 2, nil, 50*time.Millisecond, codes.Error),
		newReadOnlySpan("forced-latency", 3, nil, 2*time.Second, codes.Unset),
	}); err != nil {
		t.Fatalf("ExportSpans() error = %v", err)
	}

	if len(exporter.exported) != 2 {
		t.Fatalf("exported spans = %d, want 2", len(exporter.exported))
	}
	if exporter.exported[0].Name() != "forced-error" || exporter.exported[1].Name() != "forced-latency" {
		t.Fatalf("unexpected exported spans = %#v", exportedSpanNames(exporter.exported))
	}
}

func TestLogFilteringExporterDropsBelowSeverityThreshold(t *testing.T) {
	exporter := &recordingLogExporter{}
	filter := &logFilteringExporter{
		next: exporter,
		policy: Policy{
			LogMinSeverity: logapi.SeverityWarn,
		},
	}

	records := []sdklog.Record{
		logtest.RecordFactory{Severity: logapi.SeverityInfo}.NewRecord(),
		logtest.RecordFactory{Severity: logapi.SeverityWarn}.NewRecord(),
		logtest.RecordFactory{Severity: logapi.SeverityError}.NewRecord(),
	}
	if err := filter.Export(context.Background(), records); err != nil {
		t.Fatalf("Export() error = %v", err)
	}

	if len(exporter.exported) != 2 {
		t.Fatalf("exported records = %d, want 2", len(exporter.exported))
	}
	if got := exporter.exported[0].Severity(); got != logapi.SeverityWarn {
		t.Fatalf("first exported severity = %v, want %v", got, logapi.SeverityWarn)
	}
	if got := exporter.exported[1].Severity(); got != logapi.SeverityError {
		t.Fatalf("second exported severity = %v, want %v", got, logapi.SeverityError)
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
		resolvePolicy(Metadata{Environment: "test", Profile: ProfileBalanced}),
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

type recordingSpanExporter struct {
	exported []sdktrace.ReadOnlySpan
}

func (e *recordingSpanExporter) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	e.exported = append(e.exported, spans...)
	return nil
}

func (e *recordingSpanExporter) Shutdown(context.Context) error {
	return nil
}

type recordingLogExporter struct {
	exported []sdklog.Record
}

func (e *recordingLogExporter) Export(_ context.Context, records []sdklog.Record) error {
	e.exported = append(e.exported, records...)
	return nil
}

func (e *recordingLogExporter) Shutdown(context.Context) error {
	return nil
}

func (e *recordingLogExporter) ForceFlush(context.Context) error {
	return nil
}

func exportedSpanNames(spans []sdktrace.ReadOnlySpan) []string {
	names := make([]string, 0, len(spans))
	for _, span := range spans {
		names = append(names, span.Name())
	}
	return names
}

func newReadOnlySpan(name string, traceByte byte, attrs []attribute.KeyValue, duration time.Duration, status codes.Code) sdktrace.ReadOnlySpan {
	span := tracetest.SpanStub{
		Name:        name,
		SpanContext: traceapi.NewSpanContext(traceapi.SpanContextConfig{TraceID: traceapi.TraceID{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, traceByte}}),
		StartTime:   time.Unix(0, 0),
		EndTime:     time.Unix(0, 0).Add(duration),
		Attributes:  attrs,
		Status:      sdktrace.Status{Code: status},
	}

	return span.Snapshot()
}
