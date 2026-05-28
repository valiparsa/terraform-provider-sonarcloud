package provider

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// testAccProtoV6ProviderFactories wires this provider into the
// terraform-plugin-testing acceptance harness. Acceptance tests reference this
// map under `ProtoV6ProviderFactories`.
var testAccProtoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"sonarcloud": providerserver.NewProtocol6WithError(New("test")()),
}

// testAccPreCheck fails the test early if the environment isn't configured for
// a real SonarCloud run. Acceptance tests are skipped unless `TF_ACC=1`
// is set (standard Terraform convention); this guards against running them
// against the live API by accident.
func testAccPreCheck(t *testing.T) {
	t.Helper()
	for _, k := range []string{"SONARCLOUD_TOKEN", "SONARCLOUD_ORGANIZATION"} {
		if os.Getenv(k) == "" {
			t.Fatalf("acceptance tests require %s to be set", k)
		}
	}
}

func TestValidateBaseURL(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantErr string // substring; empty means no error
	}{
		{"sonarcloud default", "https://sonarcloud.io", ""},
		{"https with port", "https://sonarcloud.io:443", ""},
		{"http loopback localhost", "http://localhost:8080", ""},
		{"http loopback 127.0.0.1", "http://127.0.0.1:8080", ""},
		{"http loopback ipv6", "http://[::1]:8080", ""},
		{"http public host rejected", "http://sonarcloud.io", "HTTPS is required"},
		{"unknown scheme", "ftp://sonarcloud.io", "HTTPS is required"},
		{"missing scheme", "sonarcloud.io", "missing a scheme or host"},
		{"empty", "", "missing a scheme or host"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateBaseURL(tc.raw)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestProvider_MetadataExposesNameAndVersion(t *testing.T) {
	p := New("1.2.3")()
	var resp provider.MetadataResponse
	p.Metadata(context.Background(), provider.MetadataRequest{}, &resp)
	if resp.TypeName != "sonarcloud" {
		t.Errorf("TypeName = %q, want sonarcloud", resp.TypeName)
	}
	if resp.Version != "1.2.3" {
		t.Errorf("Version = %q, want 1.2.3 (must be propagated from New)", resp.Version)
	}
}

func TestProvider_SchemaMarksTokenSensitive(t *testing.T) {
	p := New("test")()
	var resp provider.SchemaResponse
	p.Schema(context.Background(), provider.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	tok, ok := resp.Schema.Attributes["token"]
	if !ok {
		t.Fatal("token attribute missing")
	}
	if !tok.IsSensitive() {
		t.Error("token attribute must be Sensitive so it is redacted in plan output")
	}
}

func TestProvider_RegistersExpectedResourcesAndDataSources(t *testing.T) {
	p := New("test")()
	if got := len(p.Resources(context.Background())); got != 3 {
		t.Errorf("Resources count = %d, want 3", got)
	}
	if got := len(p.DataSources(context.Background())); got != 0 {
		t.Errorf("DataSources count = %d, want 0", got)
	}
}

func TestIsLoopback(t *testing.T) {
	cases := map[string]bool{
		"localhost":     true,
		"127.0.0.1":     true,
		"::1":           true,
		"sonarcloud.io": false,
		"192.168.1.1":   false,
		"":              false,
	}
	for host, want := range cases {
		if got := isLoopback(host); got != want {
			t.Errorf("isLoopback(%q) = %v, want %v", host, got, want)
		}
	}
}
