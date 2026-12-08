package onvif

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestEventRequestHTTPDigest(t *testing.T) {
	var calls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || !strings.Contains(string(body), "UsernameToken") || !strings.Contains(string(body), "GetEventProperties") {
			t.Errorf("SOAP authentication or operation missing")
		}
		a := r.Header.Get("Authorization")
		switch calls.Add(1) {
		case 1:
			if a != "" {
				t.Errorf("HTTP auth must not precede the challenge")
			}
			w.Header().Add("WWW-Authenticate", "Basic realm=\"test\"")
			w.Header().Add("WWW-Authenticate", `Digest realm="test", nonce="nonce", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
		case 2:
			if !strings.HasPrefix(a, "Digest ") || !strings.Contains(a, `uri="/onvif/Events?a=b"`) {
				t.Errorf("expected Digest authentication for the request URI")
			}
			_, _ = io.WriteString(w, "<ok/>")
		default:
			t.Errorf("unexpected extra request")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer ts.Close()
	c := &Client{url: &url.URL{User: url.UserPassword("test", "secret")}}
	got, err := c.EventRequest(ts.URL+"/onvif/Events?a=b", "<tev:GetEventProperties/>")
	if err != nil || string(got) != "<ok/>" || calls.Load() != 2 {
		t.Fatalf("got %q, err=%v, calls=%d", got, err, calls.Load())
	}
}
