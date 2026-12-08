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
			c.cameras, c.readAt = []Camera{cam}, time.Now()
			c.ucams = parseAccessToken(testToken())
			c.http = &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/api/v0/cameras/this/" {
					t.Errorf("unexpected request %s", req.URL.Path)
				}
				return &http.Response{StatusCode: tt.status, Body: &trackedBody{Reader: strings.NewReader(tt.body)}}, nil
			})}
			if url, err := c.LiveURL(context.Background(), cam.Ref); url != "" || err == nil {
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
