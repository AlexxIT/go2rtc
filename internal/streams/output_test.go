package streams

import (
	"errors"
	"io"
	"net/url"
	"testing"
)

func TestOutput(t *testing.T) {
	resetTestStreams(t)

	old := outputHandlers
	outputHandlers = map[string]OutputHandler{}
	t.Cleanup(func() { outputHandlers = old })

	stream := NewStream(nil)
	streams["camera"] = stream

	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()

	want := errors.New("output handler error")
	var format string
	for _, name := range []string{"nut", "test"} {
		HandleOutputFunc(name, func(s *Stream, query url.Values, input io.ReadCloser, output io.WriteCloser) error {
			if s != stream || input != r || output != w || query.Has("format") || !query.Has("audio") {
				t.Fatalf("unexpected handler arguments: %v", query)
			}
			format = name
			return want
		})
	}

	for _, tt := range []struct{ target, format string }{
		{"camera?audio", "nut"},
		{"camera?format=nut&audio", "nut"},
		{"camera?format=test&audio", "test"},
	} {
		format = ""
		if err := output(tt.target, r, w); !errors.Is(err, want) || format != tt.format {
			t.Fatalf("%s: %s, %v", tt.target, format, err)
		}
	}

	for _, target := range []string{"missing?audio", "camera?format=unknown", "camera?audio=%"} {
		format = ""
		if err := output(target, r, w); err == nil || format != "" {
			t.Fatalf("%s: %s, %v", target, format, err)
		}
	}
}
