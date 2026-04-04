package backendobs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
