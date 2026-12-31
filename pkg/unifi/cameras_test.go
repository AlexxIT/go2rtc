package unifi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/creds"
)

func TestGetCameras(t *testing.T) {
	var gotKey, gotPath string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("X-API-KEY")
		gotPath = r.URL.Path
		if gotKey != "secret-discovery-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`[
			{"id":"cam1","name":"Front Doorbell","type":"UVC G4 Doorbell Pro PoE","state":"CONNECTED","featureFlags":{"hasSpeaker":true}},
			{"id":"cam2","name":"Side Turret","type":"UVC G5 Turret Ultra","state":"CONNECTED","featureFlags":{"hasSpeaker":false}}
		]`))
	}))
	defer srv.Close()

	wantHost := strings.TrimPrefix(srv.URL, "https://")

	for _, rawHost := range []string{wantHost, "  " + wantHost + " ", "https://" + wantHost + "/protect/devices"} {
		cams, host, err := GetCameras(context.Background(), rawHost, "secret-discovery-key")
		noErr(t, err)
		eq(t, wantHost, host)
		eq(t, "/proxy/protect/integration/v1/cameras", gotPath)
		eq(t, 2, len(cams))
		eq(t, "cam1", cams[0].ID)
		eq(t, "Front Doorbell", cams[0].Name)
		eq(t, "UVC G4 Doorbell Pro PoE", cams[0].Type)
		eq(t, true, cams[0].FeatureFlags.HasSpeaker)
		eq(t, false, cams[1].FeatureFlags.HasSpeaker)
	}

	// API key registered for log redaction
	if s := creds.SecretString("api_key=secret-discovery-key"); strings.Contains(s, "secret-discovery-key") {
		t.Fatalf("api key was not registered with creds: %s", s)
	}

	// Auth failure
	if _, _, err := GetCameras(context.Background(), wantHost, "wrong-key"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v, want 401", err)
	}

	// Invalid host / missing inputs
	for _, tc := range [][2]string{
		{"", "key"},
		{"   ", "key"},
		{"https://", "key"},
		{"user:pass@" + wantHost, "key"},
		{wantHost, ""},
	} {
		if _, _, err := GetCameras(context.Background(), tc[0], tc[1]); err == nil {
			t.Fatalf("expected error for host=%q apiKey=%q", tc[0], tc[1])
		}
	}

	// IPv6 normalization
	gotV6, err := normalizeHost("fd00::1")
	noErr(t, err)
	eq(t, "[fd00::1]", gotV6)

	// Redirects must not be followed (protects X-API-KEY)
	redir := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.com/", http.StatusFound)
	}))
	defer redir.Close()
	if _, _, err := GetCameras(context.Background(), strings.TrimPrefix(redir.URL, "https://"), "secret-discovery-key"); err == nil || !strings.Contains(err.Error(), "302") {
		t.Fatalf("redirect err = %v, want 302", err)
	}

	// Hostname must require trusted TLS certificate
	_, port, _ := strings.Cut(wantHost, ":")
	if _, _, err := GetCameras(context.Background(), "localhost:"+port, "secret-discovery-key"); err == nil {
		t.Fatal("expected TLS verification error for hostname")
	}
}
