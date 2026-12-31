package ufanet

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func testToken() string {
	claims := fmt.Sprintf(`{"exp":%d}`, time.Now().Add(time.Hour).Unix())
	return "fixture." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".fixture"
}

func TestCatalogAndLiveURL(t *testing.T) {
	var logins, refreshes, exchanges, liveRequests, metadataRequests atomic.Int32
	access, bearer := testToken(), testToken()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/api/v1/auth/auth_by_contract/":
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil ||
				body["contract"] != "example-contract" || body["password"] != "example-password" ||
				r.Method != http.MethodPost || auth != "" {
				t.Error("invalid login request")
			}
			logins.Add(1)
			fmt.Fprintf(w, `{"token":{"access":%q,"refresh":"fixture-refresh"}}`, access)
		case "/api/v1/auth/refresh/":
			refreshes.Add(1)
			fmt.Fprintf(w, `{"access":%q,"refresh":"fixture-refresh"}`, access)
		case "/api/v0/auth/":
			if auth != "JWT "+access || r.Method != http.MethodPost || r.URL.Query().Get("ttl") != "20800" {
				t.Error("invalid UCAMS exchange")
			}
			exchanges.Add(1)
			fmt.Fprintf(w, `{"token":%q}`, bearer)
		case "/api/v0/skud/shared/", "/api/v0/skud/":
			if auth != "JWT "+access || r.Method != http.MethodGet {
				t.Error("invalid intercom list request")
			}
			if r.URL.Path == "/api/v0/skud/shared/" {
				fmt.Fprint(w, `[{"custom_name":"Door","cctv_number":12}]`)
			} else {
				fmt.Fprint(w, `[{"string_view":"Porch","cctv_number":"0043"},{"cctv_number":null}]`)
			}
		case "/api/v0/cameras/my/":
			var body struct{ Page int }
			if auth != "Bearer "+bearer || json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("invalid cached UCAMS inventory request")
			}
			switch body.Page {
			case 1:
				fmt.Fprint(w, `{"results":[{"number":"12","title":"Duplicate","address":"Entrance","streams_count":2,"is_llhls_enabled":false},{"number":"yard","title":"Yard"}],"page":{"next":2}}`)
			case 2:
				fmt.Fprint(w, `{"results":[{"number":"side","title":"Side","address":"North wall","streams_count":4,"is_llhls_enabled":false},{"number":null}],"page":{"next":null}}`)
			default:
				t.Errorf("unexpected camera page %d", body.Page)
			}
		case "/api/v0/cameras/this/":
			var body struct {
				Numbers []string
				Fields  []string
			}
			if auth != "Bearer "+bearer || json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("invalid UCAMS detail request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if slices.Contains(body.Fields, "streams_count") {
				metadataRequests.Add(1)
				if !slices.Equal(body.Numbers, []string{"0043", "yard"}) || slices.Contains(body.Fields, "token_l") {
					t.Errorf("unexpected stream count lookup: %+v", body)
				}
				fmt.Fprint(w, `{"results":[{"number":"0043","streams_count":3,"address":"Porch address","is_llhls_enabled":true},{"number":"yard","streams_count":0},{"number":"unknown","streams_count":3}]}`)
				return
			}
			if len(body.Numbers) != 1 {
				t.Error("invalid live source request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fmt.Fprintf(w, `{"results":[{"number":%q,"token_l":"media+%d","server":{"domain":"media.example.test"}}]}`,
				body.Numbers[0], liveRequests.Add(1))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	c := New("example-contract", "example-password")
	c.accountURL, c.cameraURL = server.URL, server.URL
	ctx := context.Background()

	cameras, err := c.Cameras(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(cameras) != 4 || cameras[0].Name != "Door" || cameras[0].Kind != "intercom" || cameras[3].Name != "Yard" ||
		cameras[0].Streams != 2 || cameras[1].Streams != 3 || cameras[2].Streams != 2 || cameras[3].Streams != 1 {
		t.Fatalf("unexpected camera catalog: %+v", cameras)
	}
	if cameras[0].Location != "Entrance" || cameras[1].Location != "Porch address" ||
		cameras[0].LLHLS || !cameras[1].LLHLS {
		t.Fatal("camera locations and capabilities were not merged")
	}

	next := func(ref, scheme, path, token, tracks string, stream int, protocol StreamProtocol) {
		t.Helper()
		source, err := c.LiveURL(ctx, ref, stream, protocol)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(source)
		if err != nil || u.Host != "media.example.test" || u.Scheme != scheme ||
			u.Path != path || u.Query().Get("token") != token || u.Query().Get("tracks") != tracks {
			t.Fatalf("unexpected live URL: %q", source)
		}
	}
	next(cameras[0].Ref, "https", "/12/index.m3u8", "media+1", "v1a1", 1, HLS)
	next(cameras[0].Ref, "rtsp", "/12", "media+2", "v2a1", 2, RTSP)
	next(cameras[1].Ref, "https", "/0043/index.m3u8", "media+3", "v3a1", 3, HLS)
	next(cameras[1].Ref, "https", "/0043/index.ll.m3u8", "media+4", "v1a1", 1, LLHLS)
	if _, err = c.LiveURL(ctx, "another-account-camera", 1, HLS); err == nil || liveRequests.Load() != 4 {
		t.Fatal("an unknown source must be rejected before requesting a live token")
	}
	if _, err = c.LiveURL(ctx, cameras[0].Ref, 3, RTSP); err == nil || liveRequests.Load() != 4 {
		t.Fatal("an unavailable stream must be rejected before requesting a live token")
	}
	for _, invalid := range []struct {
		camera, stream int
		protocol       StreamProtocol
	}{
		{0, 1, LLHLS},
		{1, 2, LLHLS},
		{0, 1, "invalid"},
	} {
		if _, err = c.LiveURL(ctx, cameras[invalid.camera].Ref, invalid.stream, invalid.protocol); err == nil || liveRequests.Load() != 4 {
			t.Fatal("an unavailable protocol must be rejected before requesting a live token")
		}
	}
	if logins.Load() != 1 || exchanges.Load() != 1 || metadataRequests.Load() != 1 {
		t.Fatal("opening multiple cameras should reuse the account session")
	}

	c.access, c.ucams = accessToken{}, accessToken{}
	if _, err = c.Cameras(ctx, true); err != nil {
		t.Fatal(err)
	}
	if refreshes.Load() != 1 || logins.Load() != 1 || exchanges.Load() != 2 {
		t.Fatal("an expired access token should refresh the account session")
	}
}

func TestRepeatedCatalogPageIsRejected(t *testing.T) {
	var pages atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v0/cameras/my/" {
			pages.Add(1)
			fmt.Fprint(w, `{"results":[],"page":{"next":1}}`)
			return
		}
		fmt.Fprint(w, `[]`)
	}))
	defer server.Close()
	c := New("example", "example")
	c.accountURL, c.cameraURL = server.URL, server.URL
	c.access, c.ucams = parseAccessToken(testToken()), parseAccessToken(testToken())
	if _, err := c.Cameras(context.Background(), true); err == nil || pages.Load() != 1 {
		t.Fatal("repeated page should stop the discovery request")
	}
}
