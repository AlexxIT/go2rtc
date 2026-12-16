package app

import (
	"reflect"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/yaml"
)

func TestParseConfString(t *testing.T) {
	const source = "rtsp://user:pass@192.168.10.90/cam/realmonitor?channel=1&subtype=0&unicast=true&proto=Onvif"

	for _, tt := range []struct {
		input string
		want  map[string]any
	}{
		{"streams.cam=" + source, map[string]any{"streams": map[string]any{"cam": source}}},
		{"log.level=trace", map[string]any{"log": map[string]any{"level": "trace"}}},
		{"api.listen=''", map[string]any{"api": map[string]any{"listen": ""}}},
		{"api.listen=", map[string]any{"api": map[string]any{"listen": nil}}},
		{"test.enabled=true", map[string]any{"test": map[string]any{"enabled": true}}},
		{"test.nested.number=42", map[string]any{"test": map[string]any{"nested": map[string]any{"number": 42}}}},
		{"test.list=[one, two]", map[string]any{"test": map[string]any{"list": []any{"one", "two"}}}},
		{"test.object={enabled: true}", map[string]any{"test": map[string]any{"object": map[string]any{"enabled": true}}}},
	} {
		t.Run(tt.input, func(t *testing.T) {
			var got map[string]any
			if err := yaml.Unmarshal(parseConfString(tt.input), &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %#v, want %#v", got, tt.want)
			}
		})
	}
}
