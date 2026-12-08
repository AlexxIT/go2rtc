package ufanet

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/ufanet"
)

const cameraRef = "6a476e5f4fb75a1d5e43a323"

type testClient struct {
	catalog []ufanet.Camera
	link    string
	err     error
	ref     string
	stream  int
}

func (c *testClient) Cameras(_ context.Context, refresh bool) ([]ufanet.Camera, error) {
	if !refresh {
		return nil, errors.New("expected a fresh catalog")
	}
	return c.catalog, c.err
}

func (c *testClient) LiveURL(_ context.Context, ref string, stream int) (string, error) {
	c.ref, c.stream = ref, stream
	return c.link, c.err
}

type testProducer struct {
	core.Producer
	url string
}

func (p *testProducer) SetURL(value string) { p.url = value }

func TestInitRegistersSourceAndCatalog(t *testing.T) {
	originalMux := http.DefaultServeMux
	http.DefaultServeMux = http.NewServeMux()
	t.Cleanup(func() { http.DefaultServeMux = originalMux })

	Init()
	if !streams.HasProducer("ufanet://home/" + cameraRef) {
		t.Fatal("Ufanet source was not registered")
	}
	w := httptest.NewRecorder()
	http.DefaultServeMux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/ufanet", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unconfigured catalog status = %d, want 404", w.Code)
	}
}

func TestRegisterValidatesAccounts(t *testing.T) {
	originalMux := http.DefaultServeMux
	http.DefaultServeMux = http.NewServeMux()
	t.Cleanup(func() { http.DefaultServeMux = originalMux })

	register(map[string]configuredAccount{
		"home":      {Contract: "fixture", Password: "fixture"},
		"no-login":  {Password: "fixture"},
		"no-secret": {Contract: "fixture"},
		"bad alias": {Contract: "fixture", Password: "fixture"},
	})
	for _, alias := range []string{"no-login", "no-secret", "bad%20alias"} {
		w := httptest.NewRecorder()
		http.DefaultServeMux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/ufanet?account="+alias, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("incomplete account %q returned status %d", alias, w.Code)
		}
	}
	if _, err := streams.GetProducer("ufanet://home/no-camera-reference"); err == nil ||
		err.Error() != "invalid Ufanet camera reference" {
		t.Fatalf("registered source did not validate its reference: %v", err)
	}
}

func TestCatalogReturnsAccountScopedSources(t *testing.T) {
	camera := ufanet.Camera{Ref: cameraRef, Name: "Front door", Kind: "intercom", Streams: 1}
	multiple := camera
	multiple.Streams = 3
	accounts := map[string]account{
		"work": {client: &testClient{catalog: []ufanet.Camera{camera}}},
		"home": {client: &testClient{catalog: []ufanet.Camera{multiple}}},
	}

	for _, tt := range []struct {
		name, method, query string
		status, length      int
		first               string
	}{
		{"all accounts", http.MethodGet, "", 200, 4, "home"},
		{"one account", http.MethodGet, "?account=work", 200, 1, "work"},
		{"unknown account", http.MethodGet, "?account=unknown", 404, 0, ""},
		{"unsupported method", http.MethodPost, "", 405, 0, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			catalog(accounts, w, httptest.NewRequest(tt.method, "/api/ufanet"+tt.query, nil))
			if w.Code != tt.status {
				t.Fatalf("status = %d, want %d", w.Code, tt.status)
			}
			if tt.status != 200 {
				return
			}
			var body struct{ Sources []api.Source }
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if len(body.Sources) != tt.length {
				t.Fatalf("sources = %+v, want %d", body.Sources, tt.length)
			}
			first := body.Sources[0]
			if first.URL != "ufanet://"+tt.first+"/"+cameraRef ||
				first.ID != "ufanet_"+tt.first+"_"+cameraRef || first.Name != camera.Name {
				t.Fatalf("unexpected source: %+v", first)
			}
			if tt.first == "home" {
				for i, index := range []string{"2", "3"} {
					extra := body.Sources[i+1]
					if extra.ID != first.ID+"_v"+index || extra.URL != first.URL+"/"+index ||
						extra.Name != camera.Name || !strings.HasSuffix(extra.Info, " / v"+index) {
						t.Fatalf("unexpected additional source: %+v", extra)
					}
				}
			}
		})
	}

	w := httptest.NewRecorder()
	accounts["home"] = account{client: &testClient{err: errors.New("private upstream error")}}
	catalog(accounts, w, httptest.NewRequest(http.MethodGet, "/api/ufanet?account=home", nil))
	if w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "private upstream") {
		t.Fatalf("unexpected upstream failure response: %d %q", w.Code, w.Body.String())
	}
}

func TestDialResolvesAndRedactsLiveURL(t *testing.T) {
	const signedURL = "https://media.example.test/1/index.m3u8?token=fixture"
	const source = "ufanet://home/" + cameraRef
	client := &testClient{link: signedURL}
	accounts := map[string]account{"home": {client: client}}

	var opened string
	open := func(value string) (core.Producer, error) {
		opened = value
		return &testProducer{}, nil
	}
	streams.HandleFunc("https", open)
	streams.HandleFunc("ffmpeg", open)
	for _, tt := range []struct {
		ffmpeg bool
		opened string
		suffix string
		stream int
	}{
		{false, signedURL, "", 1},
		{false, signedURL, "/2", 2},
		{true, "ffmpeg:" + signedURL + "#video=copy#audio=copy", "/3", 3},
	} {
		accounts["home"] = account{client: client, ffmpeg: tt.ffmpeg}
		p, err := dial(accounts, source+tt.suffix)
		if err != nil {
			t.Fatal(err)
		}
		if opened != tt.opened || client.ref != cameraRef || client.stream != tt.stream || p.(*testProducer).url != source+tt.suffix {
			t.Fatalf("unexpected dial: opened %q, reference %q, exposed URL %q",
				opened, client.ref, p.(*testProducer).url)
		}
	}

	for _, invalid := range []string{
		"ufanet://%",
		"https://home/" + cameraRef,
		"ufanet://user:password@home/" + cameraRef,
		source + "?token=private",
		source + "#private",
		source + "/4",
		source + "/",
		"ufanet://home/invalid",
		"ufanet://unknown/" + cameraRef,
	} {
		if _, err := dial(accounts, invalid); err == nil {
			t.Errorf("dial accepted invalid source %q", invalid)
		}
	}

	accounts["home"] = account{client: client}
	client.err = errors.New("catalog unavailable")
	if _, err := dial(accounts, source); !errors.Is(err, client.err) {
		t.Fatalf("dial returned %v, want provider failure", err)
	}
	client.err = nil
	streams.HandleFunc("https", func(_ string) (core.Producer, error) {
		return nil, errors.New(signedURL)
	})
	if _, err := dial(accounts, source); err == nil || strings.Contains(err.Error(), signedURL) {
		t.Fatalf("dial did not redact signed URL from the player error: %v", err)
	}
}
