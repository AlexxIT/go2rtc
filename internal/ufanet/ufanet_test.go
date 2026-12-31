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
	catalog  []ufanet.Camera
	link     string
	err      error
	ref      string
	stream   int
	protocol ufanet.StreamProtocol
}

func (c *testClient) Cameras(_ context.Context, refresh bool) ([]ufanet.Camera, error) {
	if !refresh {
		return nil, errors.New("expected a fresh catalog")
	}
	return c.catalog, c.err
}

func (c *testClient) LiveURL(_ context.Context, ref string, stream int, protocol ufanet.StreamProtocol) (string, error) {
	c.ref, c.stream, c.protocol = ref, stream, protocol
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
	camera := ufanet.Camera{Ref: cameraRef, Name: "Front door", Kind: "intercom", Location: "Entry", Streams: 1}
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
		{"all accounts", http.MethodGet, "", 200, 8, "home"},
		{"one account", http.MethodGet, "?account=work", 200, 2, "work"},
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
				first.ID != "ufanet_"+tt.first+"_"+cameraRef || first.Name != camera.Name ||
				first.Location != camera.Location || !strings.HasSuffix(first.Info, " / HLS v1") {
				t.Fatalf("unexpected source: %+v", first)
			}
			rtsp := body.Sources[1]
			if rtsp.URL != first.URL+"/rtsp" || rtsp.ID != first.ID+"_rtsp" ||
				!strings.HasSuffix(rtsp.Info, " / RTSP v1") {
				t.Fatalf("unexpected RTSP source: %+v", rtsp)
			}
			if tt.first == "home" {
				for i, index := range []string{"2", "3"} {
					extra := body.Sources[2*(i+1)]
					if extra.ID != first.ID+"_v"+index || extra.URL != first.URL+"/"+index ||
						extra.Name != camera.Name || !strings.HasSuffix(extra.Info, " / HLS v"+index) {
						t.Fatalf("unexpected additional source: %+v", extra)
					}
					lowLatency := body.Sources[2*(i+1)+1]
					if lowLatency.URL != extra.URL+"/rtsp" || lowLatency.ID != extra.ID+"_rtsp" {
						t.Fatalf("unexpected additional RTSP source: %+v", lowLatency)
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

func TestCatalogLLHLSOptIn(t *testing.T) {
	camera := ufanet.Camera{Ref: cameraRef, Name: "Front door", Kind: "intercom", Streams: 1, LLHLS: true}
	for _, ffmpeg := range []bool{false, true} {
		w := httptest.NewRecorder()
		catalog(map[string]account{"home": {client: &testClient{catalog: []ufanet.Camera{camera}}, ffmpeg: ffmpeg}},
			w, httptest.NewRequest(http.MethodGet, "/api/ufanet", nil))
		var body struct{ Sources []api.Source }
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if !ffmpeg {
			if len(body.Sources) != 1 {
				t.Fatal("catalog offered LL-HLS without explicit FFmpeg configuration")
			}
			continue
		}
		if len(body.Sources) != 2 || !strings.HasSuffix(body.Sources[1].URL, "/llhls") ||
			!strings.HasSuffix(body.Sources[1].Info, " / LL-HLS v1") {
			t.Fatalf("unexpected LL-HLS catalog: %+v", body.Sources)
		}
	}
}

func TestDialResolvesAndRedactsLiveURL(t *testing.T) {
	const signedURL = "https://media.example.test/1/index.m3u8?token=fixture"
	const rtspURL = "rtsp://media.example.test/1?token=fixture"
	const llhlsURL = "https://media.example.test/1/index.ll.m3u8?token=fixture"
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
	streams.HandleFunc("rtsp", open)
	for _, tt := range []struct {
		ffmpeg   bool
		link     string
		opened   string
		suffix   string
		stream   int
		protocol ufanet.StreamProtocol
	}{
		{false, signedURL, signedURL, "", 1, ufanet.HLS},
		{false, signedURL, signedURL, "/2", 2, ufanet.HLS},
		{true, signedURL, "ffmpeg:" + signedURL + "#video=copy#audio=copy", "/3", 3, ufanet.HLS},
		{true, rtspURL, rtspURL, "/2/rtsp", 2, ufanet.RTSP},
		{true, llhlsURL, "ffmpeg:" + llhlsURL + "#video=copy#audio=copy", "/llhls", 1, ufanet.LLHLS},
	} {
		accounts["home"] = account{client: client, ffmpeg: tt.ffmpeg}
		client.link = tt.link
		p, err := dial(accounts, source+tt.suffix)
		if err != nil {
			t.Fatal(err)
		}
		if opened != tt.opened || client.ref != cameraRef || client.stream != tt.stream ||
			client.protocol != tt.protocol || p.(*testProducer).url != source+tt.suffix {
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
	if _, err := dial(accounts, source+"/llhls"); err == nil {
		t.Fatal("dial accepted LL-HLS without explicit FFmpeg configuration")
	}
	client.link = signedURL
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
