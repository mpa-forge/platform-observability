package backendobs

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	otlploghttp "go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	logapi "go.opentelemetry.io/otel/log"
	metricapi "go.opentelemetry.io/otel/metric"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	traceapi "go.opentelemetry.io/otel/trace"
	nooptrace "go.opentelemetry.io/otel/trace/noop"
)

const instrumentationScope = "github.com/mpa-forge/platform-observability/backendobs"

// Mode identifies which telemetry delivery path the runtime should use.
type Mode string

const (
	// ModeDisabled keeps the service runnable before exporter wiring is needed.
	ModeDisabled Mode = "disabled"
	// ModeDirectOTLP exports directly to the OTLP endpoint, matching the Cloud Run path.
	ModeDirectOTLP Mode = "direct_otlp"
	// ModeCollectorGateway exports to a collector or alloy gateway, matching the GKE path.
	ModeCollectorGateway Mode = "collector_gateway"
)

// Profile identifies the runtime telemetry policy selection.
type Profile string

const (
	// ProfileBalanced is the standard baseline profile.
	ProfileBalanced Profile = "balanced"
	// ProfileCost reduces telemetry detail to stay within usage budgets.
	ProfileCost Profile = "cost"
	// ProfileDebug increases detail temporarily for incident diagnosis.
	ProfileDebug Profile = "debug"
)

// Config describes the startup inputs needed to initialize the shared backend runtime.
type Config struct {
	ServiceName            string
	ServiceVersion         string
	Environment            string
	Mode                   Mode
	Profile                Profile
	OTLPEndpoint           string
	GrafanaCloudInstanceID string
	GrafanaOTLPIngestToken string
}

// Metadata captures the normalized service identity and runtime selection used at startup.
type Metadata struct {
	ServiceName    string
	ServiceVersion string
	Environment    string
	Mode           Mode
	Profile        Profile
}

// Runtime owns the providers/exporters initialized by the shared observability contract.
type Runtime struct {
	metadata      Metadata
	policy        Policy
	shutdownFuncs []func(context.Context) error
	tracer        traceapi.Tracer
	meter         metricapi.Meter
	propagator    propagation.TextMapPropagator
	instrumentMu  sync.Mutex
	counters      map[string]metricapi.Int64Counter
	histograms    map[string]metricapi.Float64Histogram
}

// Init validates the shared config contract and initializes the backend observability runtime.
func Init(ctx context.Context, cfg Config) (*Runtime, error) {
	metadata, parsedHeaders, err := validateConfig(cfg)
	if err != nil {
		return nil, err
	}
	policy := resolvePolicy(metadata)

	textMapPropagator := propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{})
	if metadata.Mode == ModeDisabled {
		return newRuntime(
			metadata,
			policy,
			nooptrace.NewTracerProvider(),
			noopmetric.NewMeterProvider(),
			textMapPropagator,
		), nil
	}

	res, err := newResource(ctx, metadata)
	if err != nil {
		return nil, fmt.Errorf("build observability resource: %w", err)
	}

	runtime := newRuntime(metadata, policy, nil, nil, textMapPropagator)
	traceExporter, err := otlptracehttp.New(ctx,
		otlptracehttp.WithEndpointURL(cfg.OTLPEndpoint),
		otlptracehttp.WithHeaders(parsedHeaders),
	)
	if err != nil {
		return nil, fmt.Errorf("create trace exporter: %w", err)
	}
	traceProvider := sdktrace.NewTracerProvider(
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
		sdktrace.WithBatcher(&traceFilteringExporter{
			next:   traceExporter,
			policy: policy,
		}),
		sdktrace.WithResource(res),
	)
	otel.SetTracerProvider(traceProvider)
	runtime.shutdownFuncs = append(runtime.shutdownFuncs, traceProvider.Shutdown)
	runtime.tracer = traceProvider.Tracer(instrumentationScope)

	metricExporter, err := otlpmetrichttp.New(ctx,
		otlpmetrichttp.WithEndpointURL(cfg.OTLPEndpoint),
		otlpmetrichttp.WithHeaders(parsedHeaders),
	)
	if err != nil {
		_ = runtime.Shutdown(ctx)
		return nil, fmt.Errorf("create metric exporter: %w", err)
	}
	metricProvider := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExporter)),
	)
	otel.SetMeterProvider(metricProvider)
	runtime.shutdownFuncs = append(runtime.shutdownFuncs, metricProvider.Shutdown)
	runtime.meter = metricProvider.Meter(instrumentationScope)

	logExporter, err := otlploghttp.New(ctx,
		otlploghttp.WithEndpointURL(cfg.OTLPEndpoint),
		otlploghttp.WithHeaders(parsedHeaders),
	)
	if err != nil {
		_ = runtime.Shutdown(ctx)
		return nil, fmt.Errorf("create log exporter: %w", err)
	}
	logProvider := sdklog.NewLoggerProvider(
		sdklog.WithProcessor(sdklog.NewBatchProcessor(&logFilteringExporter{
			next:   logExporter,
			policy: policy,
		})),
		sdklog.WithResource(res),
	)
	runtime.shutdownFuncs = append(runtime.shutdownFuncs, logProvider.Shutdown)

	otel.SetTextMapPropagator(textMapPropagator)

	return runtime, nil
}

// Metadata returns the normalized identity/runtime information for startup diagnostics.
func (r *Runtime) Metadata() Metadata {
	if r == nil {
		return Metadata{}
	}
	return r.metadata
}

// Policy returns the resolved profile behavior for startup diagnostics and tests.
func (r *Runtime) Policy() Policy {
	if r == nil {
		return Policy{}
	}
	return r.policy
}

// Shutdown closes any providers/exporters created by Init. It is safe to call once even when telemetry is disabled.
func (r *Runtime) Shutdown(ctx context.Context) error {
	if r == nil {
		return nil
	}

	var errs []error
	for i := len(r.shutdownFuncs) - 1; i >= 0; i-- {
		if err := r.shutdownFuncs[i](ctx); err != nil {
			errs = append(errs, err)
		}
	}
	r.shutdownFuncs = nil

	return errors.Join(errs...)
}

func newRuntime(
	metadata Metadata,
	policy Policy,
	tracerProvider traceapi.TracerProvider,
	meterProvider metricapi.MeterProvider,
	propagator propagation.TextMapPropagator,
) *Runtime {
	if tracerProvider == nil {
		tracerProvider = nooptrace.NewTracerProvider()
	}
	if meterProvider == nil {
		meterProvider = noopmetric.NewMeterProvider()
	}
	if propagator == nil {
		propagator = propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{})
	}

	return &Runtime{
		metadata:   metadata,
		policy:     policy,
		tracer:     tracerProvider.Tracer(instrumentationScope),
		meter:      meterProvider.Meter(instrumentationScope),
		propagator: propagator,
		counters:   map[string]metricapi.Int64Counter{},
		histograms: map[string]metricapi.Float64Histogram{},
	}
}

func validateConfig(cfg Config) (Metadata, map[string]string, error) {
	metadata := Metadata{
		ServiceName:    strings.TrimSpace(cfg.ServiceName),
		ServiceVersion: strings.TrimSpace(cfg.ServiceVersion),
		Environment:    strings.TrimSpace(cfg.Environment),
		Mode:           cfg.Mode,
		Profile:        cfg.Profile,
	}
	if metadata.ServiceVersion == "" {
		metadata.ServiceVersion = "dev"
	}
	if metadata.Profile == "" {
		metadata.Profile = ProfileBalanced
	}

	var problems []string
	if metadata.ServiceName == "" {
		problems = append(problems, "service name cannot be empty")
	}
	if metadata.Environment == "" {
		problems = append(problems, "environment cannot be empty")
	}
	if !metadata.Mode.isValid() {
		problems = append(problems, fmt.Sprintf("mode must be one of %q, %q, or %q", ModeDisabled, ModeDirectOTLP, ModeCollectorGateway))
	}
	if !metadata.Profile.isValid() {
		problems = append(problems, fmt.Sprintf("profile must be one of %q, %q, or %q", ProfileBalanced, ProfileCost, ProfileDebug))
	}

	headers := map[string]string{}
	if metadata.Mode != ModeDisabled {
		if strings.TrimSpace(cfg.OTLPEndpoint) == "" {
			problems = append(problems, "OTLP endpoint cannot be empty when telemetry is enabled")
		} else if _, err := parseAbsoluteURL(cfg.OTLPEndpoint); err != nil {
			problems = append(problems, err.Error())
		}

		if strings.TrimSpace(cfg.GrafanaCloudInstanceID) == "" {
			problems = append(problems, "Grafana Cloud instance ID cannot be empty when telemetry is enabled")
		}

		if strings.TrimSpace(cfg.GrafanaOTLPIngestToken) == "" {
			problems = append(problems, "Grafana OTLP ingest token cannot be empty when telemetry is enabled")
		}

		if len(problems) == 0 {
			headers = composeGrafanaOTLPHeaders(cfg.GrafanaCloudInstanceID, cfg.GrafanaOTLPIngestToken)
		}
	}

	if len(problems) > 0 {
		return Metadata{}, nil, fmt.Errorf("invalid backend observability configuration:\n- %s", strings.Join(problems, "\n- "))
	}

	return metadata, headers, nil
}

func newResource(ctx context.Context, metadata Metadata) (*resource.Resource, error) {
	return resource.New(ctx,
		resource.WithAttributes(
			semconv.ServiceName(metadata.ServiceName),
			semconv.ServiceVersion(metadata.ServiceVersion),
			semconv.DeploymentEnvironment(metadata.Environment),
			attribute.String("platform.observability.runtime_mode", string(metadata.Mode)),
			attribute.String("platform.observability.telemetry_profile", string(metadata.Profile)),
		),
	)
}

func parseAbsoluteURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("OTLP endpoint must be an absolute URL, got %q", raw)
	}
	return parsed, nil
}

func composeGrafanaOTLPHeaders(instanceID, ingestToken string) map[string]string {
	credentials := strings.TrimSpace(instanceID) + ":" + strings.TrimSpace(ingestToken)
	return map[string]string{
		"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(credentials)),
	}
}

type traceFilteringExporter struct {
	next   sdktrace.SpanExporter
	policy Policy
}

func (e *traceFilteringExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	forcedTraceIDs := map[traceapi.TraceID]struct{}{}
	for _, span := range spans {
		if shouldForceSampleSpan(span, e.policy) {
			forcedTraceIDs[span.SpanContext().TraceID()] = struct{}{}
		}
	}

	filtered := make([]sdktrace.ReadOnlySpan, 0, len(spans))
	for _, span := range spans {
		_, forced := forcedTraceIDs[span.SpanContext().TraceID()]
		if shouldExportTrace(span.SpanContext().TraceID(), forced, e.policy) {
			filtered = append(filtered, span)
		}
	}

	if len(filtered) == 0 {
		return nil
	}

	return e.next.ExportSpans(ctx, filtered)
}

func (e *traceFilteringExporter) Shutdown(ctx context.Context) error {
	return e.next.Shutdown(ctx)
}

func shouldForceSampleSpan(span sdktrace.ReadOnlySpan, policy Policy) bool {
	if span.Status().Code == codes.Error {
		return true
	}
	if policy.HighLatencyThreshold > 0 && span.EndTime().Sub(span.StartTime()) >= policy.HighLatencyThreshold {
		return true
	}

	return shouldForceSampleAttrs(span.Attributes())
}

type logFilteringExporter struct {
	next   sdklog.Exporter
	policy Policy
}

func (e *logFilteringExporter) Export(ctx context.Context, records []sdklog.Record) error {
	filtered := make([]sdklog.Record, 0, len(records))
	for _, record := range records {
		if shouldKeepLogRecord(record, e.policy) {
			filtered = append(filtered, record.Clone())
		}
	}

	if len(filtered) == 0 {
		return nil
	}

	return e.next.Export(ctx, filtered)
}

func (e *logFilteringExporter) Shutdown(ctx context.Context) error {
	return e.next.Shutdown(ctx)
}

func (e *logFilteringExporter) ForceFlush(ctx context.Context) error {
	return e.next.ForceFlush(ctx)
}

func shouldKeepLogRecord(record sdklog.Record, policy Policy) bool {
	severity := record.Severity()
	if severity == logapi.SeverityUndefined {
		return true
	}

	return severity >= policy.LogMinSeverity
}

func (m Mode) isValid() bool {
	switch m {
	case ModeDisabled, ModeDirectOTLP, ModeCollectorGateway:
		return true
	default:
		return false
	}
}

func (p Profile) isValid() bool {
	switch p {
	case ProfileBalanced, ProfileCost, ProfileDebug:
		return true
	default:
		return false
	}
}
