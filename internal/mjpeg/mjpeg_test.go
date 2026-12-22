package mjpeg

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestFrameCacheKey(t *testing.T) {
	tests := []struct {
		name  string
		query url.Values
		want  string
	}{
		{
			name:  "includes source and output options",
			query: url.Values{"src": {"camera"}, "width": {"640"}, "height": {"480"}, "rotate": {"90"}},
			want:  "height=480&rotate=90&src=camera&width=640",
		},
		{
			name:  "includes short output option names",
			query: url.Values{"src": {"camera"}, "w": {"640"}, "h": {"480"}},
			want:  "h=480&src=camera&w=640",
		},
		{
			name:  "excludes cache lifetime and unrelated options",
			query: url.Values{"src": {"camera"}, "width": {"640"}, "cache": {"1s"}, "quality": {"80"}},
			want:  "src=camera&width=640",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cacheKey(tt.query); got != tt.want {
				t.Fatalf("frameCacheKey() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFrameCacheKeySeparatesOutputVariants(t *testing.T) {
	base := cacheKey(url.Values{"src": {"camera"}})
	width := cacheKey(url.Values{"src": {"camera"}, "width": {"640"}})
	rotate := cacheKey(url.Values{"src": {"camera"}, "rotate": {"90"}})
	otherSource := cacheKey(url.Values{"src": {"other-camera"}})

	if base == width || base == rotate || base == otherSource {
		t.Fatalf("different frame requests must have different cache keys: base=%q width=%q rotate=%q source=%q", base, width, rotate, otherSource)
	}
}

func TestFrameCacheKeyIgnoresCacheLifetime(t *testing.T) {
	short := cacheKey(url.Values{"src": {"camera"}, "cache": {"1s"}})
	long := cacheKey(url.Values{"src": {"camera"}, "cache": {"1m"}})

	if short != long {
		t.Fatalf("cache lifetime must not change the frame cache key: short=%q long=%q", short, long)
	}
}

func TestAddConsumerError(t *testing.T) {
	streams.HandleFunc("mjpegfail", func(string) (core.Producer, error) {
		return nil, errors.New("dial failed")
	})
	_, err := streams.New("mjpegfail", "mjpegfail:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { streams.Delete("mjpegfail") })

	handlers := map[string]http.HandlerFunc{
		"api/frame.jpeg":   handlerKeyframe,
		"api/stream.mjpeg": handlerStream,
		"api/stream.y4m":   apiStreamY4M,
	}

	for path, handler := range handlers {
		t.Run(path, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/"+path+"?src=mjpegfail", nil)
			w := httptest.NewRecorder()
			handler(w, r)
			if w.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want %d", w.Code, http.StatusInternalServerError)
			}
			if body := w.Body.String(); !strings.Contains(body, "dial failed") {
				t.Fatalf("body = %q, want the producer error", body)
			}
		})
	}
}
