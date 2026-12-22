package rtsp

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/rtsp"
)

func TestRTSPSVerification(t *testing.T) {
	s := httptest.NewTLSServer(nil)
	defer s.Close()
	uri := strings.Replace(s.URL, "https:", "rtsps:", 1)
	pin := fmt.Sprintf("%X", sha256.Sum256(s.Certificate().Raw))
	for _, tt := range []struct {
		option  string
		trusted bool
		wantErr bool
	}{
		{option: ""}, // preserve IP camera compatibility
		{option: "verify=1", wantErr: true},
		{option: "verify=1", trusted: true},
		{option: "fingerprint=" + pin},
		{option: "fingerprint=" + strings.Repeat("0", 64), wantErr: true},
	} {
		t.Run(tt.option, func(t *testing.T) {
			c := rtsp.NewClient(uri)
			var err error
			c.TLSConfig, err = clientTLSConfig(streams.ParseQuery(tt.option))
			if err != nil {
				t.Fatal(err)
			}
			if tt.trusted {
				c.TLSConfig.RootCAs = x509.NewCertPool()
				c.TLSConfig.RootCAs.AddCert(s.Certificate())
			}
			err = c.Dial()
			if err == nil {
				defer c.Close()
			}
			if (err != nil) != tt.wantErr {
				t.Fatalf("Dial() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestRTSPSExpiredPin(t *testing.T) {
	leaf := &x509.Certificate{Raw: []byte("cert"), NotAfter: time.Unix(1, 0)}
	cfg, err := clientTLSConfig(streams.ParseQuery(fmt.Sprintf("fingerprint=%x", sha256.Sum256(leaf.Raw))))
	if err != nil {
		t.Fatal(err)
	}
	if err = cfg.VerifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}}); err == nil {
		t.Fatal("accepted an expired pinned certificate")
	}
}

func TestRTSPSInvalidOptions(t *testing.T) {
	for _, option := range []string{
		"verify", "verify=0", "verify=1#verify=1", "fingerprint=", "fingerprint=1234",
		"fingerprint=" + strings.Repeat("z", 64), "verify=1#fingerprint=" + strings.Repeat("a", 64),
	} {
		if _, err := clientTLSConfig(streams.ParseQuery(option)); err == nil {
			t.Errorf("accepted %q", option)
		}
	}
}

func TestRTSPSRequiresDirectTLS(t *testing.T) {
	for _, source := range []string{
		"rtsp://127.0.0.1:0#verify=1",
		"rtspx://127.0.0.1:0#verify=1",
		"rtsps://127.0.0.1:0#transport=ws://127.0.0.1:0/#verify=1",
	} {
		if _, err := rtspHandler(source); err == nil || !strings.Contains(err.Error(), "direct rtsps") {
			t.Errorf("%s: unexpected error: %v", source, err)
		}
	}
}

func TestRTSPLocation(t *testing.T) {
	oldPort := Port
	Port = "18554"
	t.Cleanup(func() { Port = oldPort })

	for _, tt := range []struct {
		source string
		want   string
	}{
		{"rtsp:camera", "rtsp://127.0.0.1:18554/camera"},
		{"rtsp:test/camera", "rtsp://127.0.0.1:18554/test%2Fcamera"},
		{"rtsp:test%2Fcamera", "rtsp://127.0.0.1:18554/test%252Fcamera"},
		{"rtsp:camera#backchannel=0", "rtsp://127.0.0.1:18554/camera#backchannel=0"},
		{"rtsp://example.com/stream", ""},
		{"rtsp://example.com/stream#backchannel=0", ""},
		{"rtsp:", ""},
	} {
		t.Run(tt.source, func(t *testing.T) {
			got, err := rtspLocation(tt.source)
			if err != nil || got != tt.want {
				t.Fatalf("location = %q, error = %v, want %q", got, err, tt.want)
			}
		})
	}
}
