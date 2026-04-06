package backendobs

import (
	"encoding/binary"
	"math"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	logapi "go.opentelemetry.io/otel/log"
	traceapi "go.opentelemetry.io/otel/trace"
)

const (
	forceSampleReasonAttrKey = attribute.Key("platform.observability.force_sample.reason")
	trafficClassAttrKey      = attribute.Key("platform.observability.traffic_class")

	trafficClassDebug    = "debug"
	trafficClassIncident = "incident"
)

// Policy captures the active profile-driven export behavior for the runtime.
type Policy struct {
	TraceSampleRatio                     float64
	HighLatencyThreshold                 time.Duration
	LogMinSeverity                       logapi.Severity
	DropSuccessfulRequestDurationMetrics bool
}

func resolvePolicy(metadata Metadata) Policy {
	policy := Policy{
		TraceSampleRatio:                     1,
		HighLatencyThreshold:                 time.Second,
		LogMinSeverity:                       logapi.SeverityInfo,
		DropSuccessfulRequestDurationMetrics: false,
	}

	switch metadata.Profile {
	case ProfileCost:
		policy.TraceSampleRatio = sampleRatioForEnvironment(metadata.Environment, 0.10, 0.02)
		policy.LogMinSeverity = logapi.SeverityWarn
		policy.DropSuccessfulRequestDurationMetrics = true
	case ProfileDebug:
		policy.TraceSampleRatio = 1
		policy.LogMinSeverity = logapi.SeverityTrace
	default:
		policy.TraceSampleRatio = sampleRatioForEnvironment(metadata.Environment, 0.25, 0.05)
		policy.LogMinSeverity = logapi.SeverityInfo
	}

	return policy
}

func sampleRatioForEnvironment(environment string, rcRatio, prodRatio float64) float64 {
	switch strings.ToLower(strings.TrimSpace(environment)) {
	case "rc":
		return rcRatio
	case "prod":
		return prodRatio
	default:
		return 1
	}
}

func shouldExportTrace(traceID traceapi.TraceID, forceSample bool, policy Policy) bool {
	if forceSample || policy.TraceSampleRatio >= 1 {
		return true
	}
	if policy.TraceSampleRatio <= 0 {
		return false
	}

	sampleValue := binary.BigEndian.Uint64(traceID[:8])
	threshold := uint64(policy.TraceSampleRatio * float64(math.MaxUint64))
	return sampleValue <= threshold
}

func shouldForceSampleAttrs(attrs []attribute.KeyValue) bool {
	for _, attr := range attrs {
		switch attr.Key {
		case forceSampleReasonAttrKey:
			if strings.TrimSpace(attr.Value.AsString()) != "" {
				return true
			}
		case trafficClassAttrKey:
			trafficClass := strings.ToLower(strings.TrimSpace(attr.Value.AsString()))
			if trafficClass == trafficClassDebug || trafficClass == trafficClassIncident {
				return true
			}
		}
	}

	return false
}

func shouldKeepDurationMetric(name string, attrs []attribute.KeyValue, policy Policy) bool {
	if !policy.DropSuccessfulRequestDurationMetrics || name != httpRequestDurationMetric {
		return true
	}

	statusClass := attributeValue(attrs, attribute.Key("http.response.status_class"))
	if statusClass == "4xx" || statusClass == "5xx" {
		return true
	}

	return false
}

func attributeValue(attrs []attribute.KeyValue, key attribute.Key) string {
	for _, attr := range attrs {
		if attr.Key == key {
			return attr.Value.AsString()
		}
	}

	return ""
}

// ForceSampleAttributes marks spans as explicit debug or incident traffic so
// the runtime policy exports the trace regardless of baseline sampling.
func ForceSampleAttributes(reason string) []attribute.KeyValue {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "manual"
	}

	return []attribute.KeyValue{
		forceSampleReasonAttrKey.String(reason),
		trafficClassAttrKey.String(trafficClassDebug),
	}
}
