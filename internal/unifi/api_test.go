package unifi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/pkg/unifi"
)

func TestAPIUnifi(t *testing.T) {
	var body string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-KEY") != "my+api/key=1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/proxy/protect/integration/v1/cameras":
			_, _ = w.Write([]byte(body))
		case "/proxy/protect/integration/v1/cameras/cam1":
			_, _ = w.Write([]byte(`{"featureFlags":{"hasSpeaker":true}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "https://")
	body = `[
		{"id":"cam1","name":" Front Doorbell ","type":"UVC G4 Doorbell Pro PoE","state":"CONNECTED","featureFlags":{"hasSpeaker":true}},
		{"id":"cam2","name":"Side Turret","type":"UVC G5 Turret Ultra","state":"CONNECTED","featureFlags":{"hasSpeaker":false}},
		{"id":"cam3","name":"","type":"UVC G3 Instant","state":"DISCONNECTED","featureFlags":{"hasSpeaker":true}}
	]`

	// POST form (used by WebUI > Add) with https:// prefix in host
	form := url.Values{
		"host":    {"https://" + host + "/"},
		"api_key": {"my+api/key=1"},
	}
	req := httptest.NewRequest("POST", "/api/unifi", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	apiUnifi(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Sources []*api.Source `json:"sources"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Sources) != 2 {
		t.Fatalf("got %d sources, want 2: %+v", len(resp.Sources), resp.Sources)
	}

	wantURL := "unifi://" + host + "/cam1?api_key=my%2Bapi%2Fkey%3D1"
	if resp.Sources[0].Name != "Front Doorbell" || resp.Sources[0].Info != "UVC G4 Doorbell Pro PoE" || resp.Sources[0].URL != wantURL {
		t.Fatalf("source[0] = %+v", resp.Sources[0])
	}
	if resp.Sources[1].Name != "cam3" || resp.Sources[1].Info != "UVC G3 Instant (DISCONNECTED)" {
		t.Fatalf("source[1] = %+v", resp.Sources[1])
	}

	// Returned URL dials cleanly with pkg/unifi
	c, err := unifi.Dial(resp.Sources[0].URL)
	if err != nil {
		t.Fatalf("Dial(%q) failed: %v", resp.Sources[0].URL, err)
	}
	_ = c.Stop()

	// GET query params also work
	getReq := httptest.NewRequest("GET", "/api/unifi?"+form.Encode(), nil)
	getRec := httptest.NewRecorder()
	apiUnifi(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", getRec.Code, getRec.Body.String())
	}

	// Validation & error statuses
	delRec := httptest.NewRecorder()
	apiUnifi(delRec, httptest.NewRequest("DELETE", "/api/unifi", nil))
	if delRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE status = %d, want 405", delRec.Code)
	}

	badRec := httptest.NewRecorder()
	apiUnifi(badRec, httptest.NewRequest("POST", "/api/unifi", nil))
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("missing params status = %d, want 400", badRec.Code)
	}

	// Only non-speaker cameras -> 404 no sources
	body = `[{"id":"cam2","name":"Side Turret","type":"UVC G5 Turret Ultra","state":"CONNECTED","featureFlags":{"hasSpeaker":false}}]`
	noSpeakerReq := httptest.NewRequest("POST", "/api/unifi", strings.NewReader(form.Encode()))
	noSpeakerReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	noSpeakerRec := httptest.NewRecorder()
	apiUnifi(noSpeakerRec, noSpeakerReq)
	if noSpeakerRec.Code != http.StatusNotFound {
		t.Fatalf("no speaker status = %d, want 404", noSpeakerRec.Code)
	}

	// Wrong API key -> 500
	badKey := url.Values{"host": {host}, "api_key": {"wrong"}}
	authReq := httptest.NewRequest("POST", "/api/unifi", strings.NewReader(badKey.Encode()))
	authReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	authRec := httptest.NewRecorder()
	apiUnifi(authRec, authReq)
	if authRec.Code != http.StatusInternalServerError {
		t.Fatalf("wrong key status = %d, want 500", authRec.Code)
	}
}
