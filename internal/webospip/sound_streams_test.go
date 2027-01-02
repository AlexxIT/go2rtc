package webospip

// Per-stream activity endpoint contract tests. rtspPort stays empty so the
// on-demand workers can never spawn ffmpeg in unit tests.
import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func testSoundStreams() *soundStreams {
	c := Config{ThresholdDBFS: -32, SoundStream: "front", TechnicalSuffixes: []string{"_pip_mjpeg", "_tv_aac"}}
	names := map[string]bool{"front": true, "back": true, "front_pip_mjpeg": true}
	return newSoundStreams(c, "", func(n string) bool { return names[n] })
}

func TestSoundStreamsDefaultStream(t *testing.T) {
	m := testSoundStreams()
	rec := httptest.NewRecorder()
	m.Handler(rec, httptest.NewRequest(http.MethodGet, "/api/webos-pip/activity", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if body := rec.Body.String(); body == "" {
		t.Fatal("empty body")
	}
}

func TestSoundStreamsSrcValidation(t *testing.T) {
	m := testSoundStreams()
	for _, src := range []string{"../etc", "front_pip_mjpeg", "front_tv_aac", "ghost", "bad name!"} {
		rec := httptest.NewRecorder()
		m.Handler(rec, httptest.NewRequest(http.MethodGet, "/api/webos-pip/activity?src="+url.QueryEscape(src), nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("src=%q status = %d, want 404", src, rec.Code)
		}
	}
}

func TestSoundStreamsValidSrc(t *testing.T) {
	m := testSoundStreams()
	for _, src := range []string{"front", "back"} {
		rec := httptest.NewRecorder()
		m.Handler(rec, httptest.NewRequest(http.MethodGet, "/api/webos-pip/activity?src="+src, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("src=%q status = %d", src, rec.Code)
		}
	}
	m.mu.Lock()
	n := len(m.byStream)
	m.mu.Unlock()
	if n != 2 {
		t.Fatalf("monitors = %d, want 2", n)
	}
}

func TestSoundStreamsCap(t *testing.T) {
	m := &soundStreams{
		threshold: -32, defaultS: "front", rtspPort: "",
		suffixes: []string{"_pip_mjpeg"},
		exists:   func(string) bool { return true },
		byStream: map[string]*SoundMonitor{},
	}
	for i := 0; i < maxSoundStreams+2; i++ {
		if mon := m.monitor(string(rune('a'+i))); mon == nil && i >= maxSoundStreams {
			// cap reached, expected
		} else if mon == nil {
			t.Fatalf("monitor %d unexpectedly nil", i)
		}
	}
	m.mu.Lock()
	n := len(m.byStream)
	m.mu.Unlock()
	if n != maxSoundStreams {
		t.Fatalf("monitors = %d, want cap %d", n, maxSoundStreams)
	}
}

func TestSoundStreamsMethod(t *testing.T) {
	m := testSoundStreams()
	rec := httptest.NewRecorder()
	m.Handler(rec, httptest.NewRequest(http.MethodPost, "/api/webos-pip/activity", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d", rec.Code)
	}
}