package streams

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/probe"
)

func TestAPIStreamsConcurrentAccess(t *testing.T) {
	resetTestStreams(t)
	HandleFunc("race", func(string) (core.Producer, error) { return nil, nil })

	// Exercise the real PUT and DELETE handlers without touching a user config.
	oldPath := app.ConfigPath
	app.ConfigPath = filepath.Join(t.TempDir(), "go2rtc.yaml")
	t.Cleanup(func() { app.ConfigPath = oldPath })
	if err := os.WriteFile(app.ConfigPath, []byte("streams:\n"), 0600); err != nil {
		t.Fatal(err)
	}

	const iterations = 50
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < iterations; i++ {
			for _, req := range []struct{ method, url string }{
				{http.MethodPut, "/api/streams?name=camera&src=race:camera"},
				{http.MethodDelete, "/api/streams?src=camera"},
			} {
				w := httptest.NewRecorder()
				apiStreams(w, httptest.NewRequest(req.method, req.url, nil))
				if w.Code != http.StatusOK {
					t.Errorf("%s: status = %d, body = %s", req.method, w.Code, w.Body)
					return
				}
			}
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < iterations; i++ {
			for _, path := range []string{"/api/streams", "/api/streams?src=camera"} {
				w := httptest.NewRecorder()
				apiStreams(w, httptest.NewRequest(http.MethodGet, path, nil))
				if w.Code != http.StatusOK && !(path != "/api/streams" && w.Code == http.StatusNotFound) {
					t.Errorf("%s: status = %d", path, w.Code)
				}
			}
			for _, path := range []string{"/api/streams.dot", "/api/streams.dot?src=camera"} {
				w := httptest.NewRecorder()
				apiStreamsDOT(w, httptest.NewRequest(http.MethodGet, path, nil))
				if w.Code != http.StatusOK {
					t.Errorf("%s: status = %d", path, w.Code)
				}
			}
		}
	}()
	close(start)
	wg.Wait()

	if Get("camera") != nil {
		t.Fatal("stream was not deleted")
	}
}

func TestAPISchemes(t *testing.T) {
	resetTestStreams(t)
	HandleFunc("rtsp", func(string) (core.Producer, error) { return nil, nil })
	HandleFunc("rtmp", func(string) (core.Producer, error) { return nil, nil })
	RedirectFunc("http", func(string) (string, error) { return "", nil })

	req := httptest.NewRequest(http.MethodGet, "/api/schemes", nil)
	w := httptest.NewRecorder()
	apiSchemes(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}
	if got := w.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	var schemes []string
	if err := json.Unmarshal(w.Body.Bytes(), &schemes); err != nil {
		t.Fatal(err)
	}
	slices.Sort(schemes)
	if want := []string{"http", "rtmp", "rtsp"}; !slices.Equal(schemes, want) {
		t.Fatalf("schemes = %v, want %v", schemes, want)
	}
}

func TestAPISchemesNoDuplicates(t *testing.T) {
	resetTestStreams(t)
	HandleFunc("duplicate", func(string) (core.Producer, error) { return nil, nil })
	RedirectFunc("duplicate", func(string) (string, error) { return "", nil })

	req := httptest.NewRequest(http.MethodGet, "/api/schemes", nil)
	w := httptest.NewRecorder()
	apiSchemes(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}
	var schemes []string
	if err := json.Unmarshal(w.Body.Bytes(), &schemes); err != nil {
		t.Fatal(err)
	}
	if want := []string{"duplicate"}; !slices.Equal(schemes, want) {
		t.Fatalf("schemes = %v, want %v", schemes, want)
	}
}

// marshalTestProducer runs a hook while the response is being built.
type marshalTestProducer struct {
	backchannelTestProducer
	onMarshal func()
}

func (p *marshalTestProducer) MarshalJSON() ([]byte, error) {
	p.onMarshal()
	return json.Marshal(p.Connection)
}

func TestAPIStreamsProbeSeparateBackchannel(t *testing.T) {
	resetTestStreams(t)

	// Two-way audio may be a separate source, for example: rtsp + dvrip backchannel.
	video := &marshalTestProducer{}
	video.done = make(chan struct{})
	video.Medias = []*core.Media{
		{Kind: core.KindVideo, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{{Name: core.CodecH264, ClockRate: 90000}}},
	}
	talk := &backchannelTestProducer{done: make(chan struct{})}
	talk.Medias = []*core.Media{
		{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{{Name: core.CodecPCMA, ClockRate: 8000}}},
	}
	HandleFunc("probevideo", func(string) (core.Producer, error) { return video, nil })
	HandleFunc("probetalk", func(string) (core.Producer, error) { return talk, nil })

	stream, err := New("camera", "probevideo:", "probetalk:")
	if err != nil {
		t.Fatal(err)
	}

	// Another viewer leaving at the same time must not close the source either.
	viewer := probe.Create("preload", url.Values{"video": {""}})
	if err = stream.AddConsumer(viewer); err != nil {
		t.Fatal(err)
	}
	video.onMarshal = func() { stream.RemoveConsumer(viewer) }

	w := httptest.NewRecorder()
	apiStreams(w, httptest.NewRequest(http.MethodGet, "/api/streams?src=camera&video=all&audio=all&microphone", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body)
	}

	var info struct {
		Producers []struct {
			Medias []string `json:"medias"`
		} `json:"producers"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if len(info.Producers) != 2 || !slices.Equal(info.Producers[1].Medias, []string{"audio, sendonly, PCMA/8000"}) {
		t.Fatalf("backchannel is missing from the probe: %s", w.Body)
	}

	// The probe must neither occupy the speaker nor keep the sources open.
	if len(talk.Senders) != 0 {
		t.Fatal("probe opened a backchannel")
	}
	for _, prod := range stream.producers {
		if prod.connection() != nil {
			t.Fatalf("probe left %s open", prod.url)
		}
	}
}
