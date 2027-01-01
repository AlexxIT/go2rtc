package api

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestMergeYAML(t *testing.T) {
	const patch = `{"webrtc":{"candidates":["192.0.2.1:8555"]}}`
	webrtc := map[string]any{"candidates": []any{"192.0.2.1:8555"}}

	tests := []struct {
		name   string
		config string
		want   map[string]any
	}{
		{"empty file", "", map[string]any{"webrtc": webrtc}},
		{"comment only", "# my cameras\n", map[string]any{"webrtc": webrtc}},
		{"null document", "null\n", map[string]any{"webrtc": webrtc}},
		{"keeps other keys", "streams:\n  cam: rtsp://192.0.2.2/stream\n", map[string]any{
			"streams": map[string]any{"cam": "rtsp://192.0.2.2/stream"},
			"webrtc":  webrtc,
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "go2rtc.yaml")
			if err := os.WriteFile(path, []byte(tt.config), 0644); err != nil {
				t.Fatal(err)
			}

			data, err := mergeYAML(path, []byte(patch))
			if err != nil {
				t.Fatal(err)
			}

			var got map[string]any
			if err = yaml.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}
