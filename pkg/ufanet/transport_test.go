package ufanet

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type testTransport func(*http.Request) (*http.Response, error)

func (fn testTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

type trackedBody struct {
	*strings.Reader
	closed bool
}

func fixtureResponse(status int, content string) *http.Response {
	return &http.Response{StatusCode: status, Body: &trackedBody{Reader: strings.NewReader(content)}}
}

func (b *trackedBody) Close() error {
	b.closed = true
	return nil
}

func TestResponseBodiesAreClosed(t *testing.T) {
	for _, tt := range []struct {
		name, body string
		status     int
		wantErr    bool
	}{
		{"valid JSON", "[]", 200, false},
		{"invalid JSON", "{", 200, true},
		{"rejected token", "untrusted upstream body", 401, true},
		{"upstream failure", "untrusted upstream body", 502, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := New("fixture", "fixture")
			body := &trackedBody{Reader: strings.NewReader(tt.body)}
			client.http = &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("Accept") != "application/json" {
					t.Error("missing JSON Accept header")
				}
				return &http.Response{StatusCode: tt.status, Body: body}, nil
			})}
			var data []string
			err := client.request(context.Background(), http.MethodGet, client.accountURL, "/fixture", "", nil, &data)
			if (err != nil) != tt.wantErr || !body.closed {
				t.Fatalf("request error = %v, response body closed = %v", err, body.closed)
			}
			if err != nil && strings.Contains(err.Error(), "untrusted upstream") {
				t.Fatalf("request exposed upstream response body: %v", err)
			}
		})
	}
}

func TestProviderRedirectIsNotFollowed(t *testing.T) {
	var redirected atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		redirected.Store(true)
	}))
	defer target.Close()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer provider.Close()

	c := New("fixture", "fixture")
	c.accountURL = provider.URL
	if _, err := c.accountToken(context.Background()); err == nil || !strings.Contains(err.Error(), "307") {
		t.Fatalf("redirect returned %v, want status error", err)
	}
	if redirected.Load() {
		t.Fatal("account credentials could be forwarded to the redirect target")
	}
}

func TestExpiredAuthorizationsRetryOnce(t *testing.T) {
	var apiRequests, refreshes, exchanges, mediaRequests atomic.Int32
	token := testToken()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v0/skud/":
			if apiRequests.Add(1) == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `[]`)
		case "/api/v1/auth/refresh/":
			refreshes.Add(1)
			fmt.Fprintf(w, `{"access":%q,"refresh":"fixture-refresh"}`, token)
		case "/api/v0/auth/":
			exchanges.Add(1)
			fmt.Fprintf(w, `{"token":"Bearer %s"}`, token)
		case "/media":
			mediaRequests.Add(1)
			if r.Header.Get("Authorization") != "Bearer "+token {
				t.Error("Bearer prefix was duplicated")
			}
			w.WriteHeader(http.StatusUnauthorized)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	c := New("fixture", "fixture")
	c.accountURL, c.cameraURL = server.URL, server.URL
	c.access = parseAccessToken(token)
	c.refresh = "fixture-refresh"
	ctx := context.Background()
	var intercoms []intercom
	if err := c.accountRequest(ctx, "/api/v0/skud/", &intercoms); err != nil ||
		apiRequests.Load() != 2 || refreshes.Load() != 1 {
		t.Fatalf("account request did not recover once: %v", err)
	}
	err := c.cameraRequest(ctx, "/media", nil, nil)
	if !errors.Is(err, errUnauthorized) || exchanges.Load() != 2 || mediaRequests.Load() != 2 {
		t.Fatalf("UCAMS request did not stop after one retry: %v", err)
	}
}

func TestInvalidAccessTokensAreNotCached(t *testing.T) {
	for _, token := range []string{"not-a-jwt", "header.payload", "a.b.c.d", "a.?.c", "a.e30.c"} {
		if parseAccessToken(token).valid() {
			t.Errorf("accepted a token without an expiration: %q", token)
		}
	}
}

func TestRequestConstructionAndTransportErrors(t *testing.T) {
	c := New("fixture", "fixture")
	unavailable := errors.New("connection failed")
	c.http = &http.Client{Transport: testTransport(func(*http.Request) (*http.Response, error) {
		return nil, unavailable
	})}
	ctx := context.Background()
	for _, tt := range []struct {
		base string
		body any
		want error
	}{
		{accountURL, make(chan string), nil},
		{"https://%", nil, nil},
		{accountURL, nil, unavailable},
	} {
		if err := c.request(ctx, http.MethodPost, tt.base, "/", "", tt.body, nil); err == nil ||
			(tt.want != nil && !errors.Is(err, tt.want)) {
			t.Fatalf("request for %q returned %v", tt.base, err)
		}
	}
}

func TestMissingTokensAndCanceledRefresh(t *testing.T) {
	c := New("fixture", "fixture")
	c.http = &http.Client{Transport: testTransport(func(*http.Request) (*http.Response, error) {
		return fixtureResponse(200, "{}"), nil
	})}
	ctx := context.Background()
	if _, err := c.accountToken(ctx); err == nil {
		t.Fatal("account login accepted an empty token response")
	}
	if err := c.accountRequest(ctx, "/fixture", nil); err == nil {
		t.Fatal("account request continued without a token")
	}
	if err := c.cameraRequest(ctx, "/fixture", nil, nil); err == nil {
		t.Fatal("camera request continued without an account token")
	}

	c.access = parseAccessToken(testToken())
	if _, err := c.cameraToken(ctx); err == nil {
		t.Fatal("UCAMS exchange accepted an empty token response")
	}
	c.access, c.refresh = accessToken{}, "fixture-refresh"
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.accountToken(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled refresh fell back to login: %v", err)
	}
}

func TestAuthorizationRetryStopsAtSecondRejection(t *testing.T) {
	for _, tt := range []struct {
		name string
		path string
	}{
		{"account", "/api/v0/skud/"},
		{"exchange", "/api/v0/auth/"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := New("fixture", "fixture")
			token := testToken()
			c.access = parseAccessToken(token)
			var rejections int
			c.http = &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == tt.path {
					rejections++
					return fixtureResponse(401, ""), nil
				}
				return fixtureResponse(200, fmt.Sprintf(`{"token":{"access":%q,"refresh":"fixture"}}`, token)), nil
			})}
			var err error
			if tt.name == "account" {
				err = c.accountRequest(context.Background(), tt.path, nil)
			} else {
				_, err = c.cameraToken(context.Background())
			}
			if !errors.Is(err, errUnauthorized) || rejections != 2 {
				t.Fatalf("retry stopped with %v after %d rejections", err, rejections)
			}
		})
	}
}

func TestCameraCatalogFailuresAndStableSorting(t *testing.T) {
	for _, tt := range []struct {
		name, path, body string
		status           int
	}{
		{"intercom error", "/api/v0/skud/shared/", "", 500},
		{"standalone error", "/api/v0/cameras/my/", "", 502},
		{"missing pagination", "/api/v0/cameras/my/", `{"results":[]}`, 200},
		{"rejected exchange", "/api/v0/auth/", "", 503},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := New("fixture", "fixture")
			c.access = parseAccessToken(testToken())
			if tt.name != "rejected exchange" {
				c.ucams = c.access
			}
			c.http = &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == tt.path {
					return fixtureResponse(tt.status, tt.body), nil
				}
				return fixtureResponse(200, "[]"), nil
			})}
			if _, err := c.LiveURL(context.Background(), "fixture", 1, HLS); err == nil {
				t.Fatal("live resolution accepted a failed camera catalog")
			}
		})
	}

	c := New("fixture", "fixture")
	c.access = parseAccessToken(testToken())
	c.ucams = c.access
	c.http = &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/api/v0/cameras/my/" {
			return fixtureResponse(200, `{"results":[{"number":"a","title":"Same"},{"number":"b","title":"Same"}],"page":{}}`), nil
		}
		return fixtureResponse(200, "[]"), nil
	})}
	cameras, err := c.Cameras(context.Background(), true)
	if err != nil || len(cameras) != 2 || cameras[0].Ref >= cameras[1].Ref {
		t.Fatalf("camera catalog was not sorted by name and reference: %v", err)
	}
}

func TestLiveURLRejectsInvalidProviderResponse(t *testing.T) {
	tests := []struct {
		name, body string
		status     int
	}{
		{"wrong camera", `{"results":[{"number":"another","token_l":"fixture","server":{"domain":"media.example.test"}}]}`, 200},
		{"missing token", `{"results":[{"number":"demo","server":{"domain":"media.example.test"}}]}`, 200},
		{"bad host", `{"results":[{"number":"demo","token_l":"fixture","server":{"domain":"user:pass@media.example.test"}}]}`, 200},
		{"invalid number", `{"results":[{"number":false,"token_l":"fixture","server":{"domain":"media.example.test"}}]}`, 200},
		{"upstream failure", "private body", 500},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := New("fixture", "fixture")
			cam := makeCamera("demo", "intercom", "Demo")
			cam.Streams = 1
			c.cameras, c.readAt = []Camera{cam}, time.Now()
			c.ucams = parseAccessToken(testToken())
			c.http = &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/api/v0/cameras/this/" {
					t.Errorf("unexpected request %s", req.URL.Path)
				}
				return &http.Response{StatusCode: tt.status, Body: &trackedBody{Reader: strings.NewReader(tt.body)}}, nil
			})}
			if url, err := c.LiveURL(context.Background(), cam.Ref, 1, HLS); url != "" || err == nil {
				t.Fatal("invalid provider response produced a stream URL")
			}
		})
	}
}

func BenchmarkCachedAuthorization(b *testing.B) {
	c := New("fixture", "fixture")
	c.access = parseAccessToken(testToken())
	c.ucams = c.access
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		_, _ = c.accountToken(ctx)
		_, _ = c.cameraToken(ctx)
	}
}
