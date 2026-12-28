package yaml

import (
	"testing"
)

func TestPatch(t *testing.T) {
	tests := []struct {
		name   string
		src    string
		path   []string
		value  any
		expect string
	}{
		{
			name:   "empty config",
			src:    "",
			path:   []string{"streams", "camera1"},
			value:  "val1",
			expect: "streams:\n  camera1: val1\n",
		},
		{
			name:   "empty main key",
			src:    "#dummy",
			path:   []string{"streams", "camera1"},
			value:  "val1",
			expect: "#dummy\nstreams:\n  camera1: val1\n",
		},
		{
			name:   "single line value",
			src:    "streams:\n  camera1: url1\n  camera2: url2",
			path:   []string{"streams", "camera1"},
			value:  "val1",
			expect: "streams:\n  camera1: val1\n  camera2: url2",
		},
		{
			name:   "next line value",
			src:    "streams:\n  camera1:\n    url1\n  camera2: url2",
			path:   []string{"streams", "camera1"},
			value:  "val1",
			expect: "streams:\n  camera1: val1\n  camera2: url2",
		},
		{
			name:   "two lines value",
			src:    "streams:\n  camera1: url1\n    url2\n  camera2: url2",
			path:   []string{"streams", "camera1"},
			value:  "val1",
			expect: "streams:\n  camera1: val1\n  camera2: url2",
		},
		{
			name:   "next two lines value",
			src:    "streams:\n  camera1:\n    url1\n    url2\n  camera2: url2",
			path:   []string{"streams", "camera1"},
			value:  "val1",
			expect: "streams:\n  camera1: val1\n  camera2: url2",
		},
		{
			name:   "add array",
			src:    "",
			path:   []string{"streams", "camera1"},
			value:  []string{"val1", "val2"},
			expect: "streams:\n  camera1:\n    - val1\n    - val2\n",
		},
		{
			name:   "remove value",
			src:    "streams:\n  camera1: url1\n  camera2: url2",
			path:   []string{"streams", "camera1"},
			value:  nil,
			expect: "streams:\n  camera2: url2",
		},
		{
			name:   "add pairings",
			src:    "homekit:\n  camera1:\nstreams:\n  camera1: url1",
			path:   []string{"homekit", "camera1", "pairings"},
			value:  []string{"val1"},
			expect: "homekit:\n  camera1:\n    pairings:\n      - val1\nstreams:\n  camera1: url1",
		},
		{
			name:   "remove pairings",
			src:    "homekit:\n  camera1:\n    pairings:\n      - val1\nstreams:\n  camera1: url1",
			path:   []string{"homekit", "camera1", "pairings"},
			value:  nil,
			expect: "homekit:\n  camera1:\nstreams:\n  camera1: url1",
		},
		{
			name:   "no new line",
			src:    "streams:\n  camera1: url1",
			path:   []string{"streams", "camera1"},
			value:  "val1",
			expect: "streams:\n  camera1: val1\n",
		},
		{
			name:   "no new line",
			src:    "streams:\n  camera1: url1\nhomekit:\n  camera1:\n    name: dummy",
			path:   []string{"homekit", "camera1", "pairings"},
			value:  []string{"val1"},
			expect: "streams:\n  camera1: url1\nhomekit:\n  camera1:\n    name: dummy\n    pairings:\n      - val1\n",
		},
		{
			name:   "comments",
			src:    "# keep\nstreams:\n  camera1: old # replaced\n  camera2: safe # keep\n",
			path:   []string{"streams", "camera1"},
			value:  "new",
			expect: "# keep\nstreams:\n  camera1: new\n  camera2: safe # keep\n",
		},
		{
			name:   "sibling comment",
			src:    "streams:\n  camera1: old\n  # belongs to camera2\n  camera2: safe\n",
			path:   []string{"streams", "camera1"},
			value:  nil,
			expect: "streams:\n  # belongs to camera2\n  camera2: safe\n",
		},
		{
			name:   "trailing comment",
			src:    "streams:\n  camera1: old\n# trailing\n\n",
			path:   []string{"streams", "camera1"},
			value:  "new",
			expect: "streams:\n  camera1: new\n# trailing\n\n",
		},
		{
			name:   "block scalar",
			src:    "streams:\n  camera1: |\n    first\n    # literal\n# trailing\n",
			path:   []string{"streams", "camera1"},
			value:  "new",
			expect: "streams:\n  camera1: new\n# trailing\n",
		},
		{
			name:   "replace list without indent",
			src:    "streams:\n  camera1:\n  - url1\n  - url2\n  camera2: safe\n",
			path:   []string{"streams", "camera1"},
			value:  "new",
			expect: "streams:\n  camera1: new\n  camera2: safe\n",
		},
		{
			name:   "remove list without indent",
			src:    "streams:\n  camera1:\n  - url1\n  - url2\n  camera2: safe\n",
			path:   []string{"streams", "camera1"},
			value:  nil,
			expect: "streams:\n  camera2: safe\n",
		},
		{
			name:   "add after list without indent",
			src:    "streams:\n  camera1:\n  - url1\n  - url2\nlog:\n  level: info\n",
			path:   []string{"streams", "camera2"},
			value:  "new",
			expect: "streams:\n  camera1:\n  - url1\n  - url2\n  camera2: new\nlog:\n  level: info\n",
		},
		{
			name:   "replace flow list",
			src:    "streams:\n  camera1: [old, older]\n  camera2: safe\n",
			path:   []string{"streams", "camera1"},
			value:  []string{"new", "newer"},
			expect: "streams:\n  camera1:\n    - new\n    - newer\n  camera2: safe\n",
		},
		{
			name:   "add to empty flow mapping",
			src:    "streams: {}\n",
			path:   []string{"streams", "camera1"},
			value:  "url",
			expect: "streams: \n  camera1: url\n",
		},
		{
			name:   "add beside empty flow mapping",
			src:    "streams: {}\n",
			path:   []string{"homekit", "camera1"},
			value:  "url",
			expect: "streams: {}\nhomekit:\n  camera1: url\n",
		},
		{
			name:   "four space indent",
			src:    "streams:\n    camera1: old\n    camera2: safe\n",
			path:   []string{"streams", "camera1"},
			value:  "new",
			expect: "streams:\n    camera1: new\n    camera2: safe\n",
		},
		{
			name:   "crlf",
			src:    "streams:\r\n  camera1: old\r\n  camera2: safe",
			path:   []string{"streams", "camera3"},
			value:  "new",
			expect: "streams:\r\n  camera1: old\r\n  camera2: safe\r\n  camera3: new\r\n",
		},
		{
			name:   "bom",
			src:    "\uFEFFstreams:\n  camera1: old\n  camera2: safe\n",
			path:   []string{"streams", "camera1"},
			value:  "new",
			expect: "\uFEFFstreams:\n  camera1: new\n  camera2: safe\n",
		},
		{
			name:   "unicode",
			src:    "streams:\n  \u043a\u0430\u043c\u0435\u0440\u0430: old\n  camera2: safe\n",
			path:   []string{"streams", "\u043a\u0430\u043c\u0435\u0440\u0430"},
			value:  "new",
			expect: "streams:\n  \u043a\u0430\u043c\u0435\u0440\u0430: new\n  camera2: safe\n",
		},
		{
			name:   "alias value",
			src:    "base: &base\n  url: old\nstreams:\n  camera1: *base\n  camera2: *base\n",
			path:   []string{"streams", "camera1"},
			value:  "new",
			expect: "base: &base\n  url: old\nstreams:\n  camera1: new\n  camera2: *base\n",
		},
		{
			name:   "numeric key",
			src:    "streams:\n  1: old\n  camera2: old\n",
			path:   []string{"streams", "camera2"},
			value:  "new",
			expect: "streams:\n  1: old\n  camera2: new\n",
		},
		{
			name:   "merge key",
			src:    "base: &base\n  level: info\nlog:\n  <<: *base\nstreams:\n  camera1: old\n",
			path:   []string{"streams", "camera1"},
			value:  "new",
			expect: "base: &base\n  level: info\nlog:\n  <<: *base\nstreams:\n  camera1: new\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := Patch([]byte(tt.src), tt.path, tt.value)
			if err != nil {
				t.Fatal(err)
			}
			if want, got := tt.expect, string(b); got != want {
				t.Fatalf("string(b) = %q, want %q", got, want)
			}
		})
	}
}

func TestPatchErrors(t *testing.T) {
	tests := []struct {
		name  string
		src   string
		path  []string
		value any
	}{
		{"empty path", "streams: {}", nil, "url"},
		{"short path", "streams: {}", []string{"streams"}, "url"},
		{"missing nested parent", "homekit: {}", []string{"homekit", "camera1", "name"}, "cam"},
		{"scalar root", "hello", []string{"streams", "camera1"}, "url"},
		{"invalid yaml", "streams: [", []string{"streams", "camera1"}, "url"},
		{"unencodable value", "streams: {}", []string{"streams", "camera1"}, func() {}},
		{"duplicate keys", "streams:\n  camera1: old\n  camera1: other\n", []string{"streams", "camera1"}, "new"},
		{"multiple documents", "streams: {}\n---\nother: value\n", []string{"streams", "camera1"}, "url"},
		{"complex key", "? [complex]\n: value\n", []string{"streams", "camera1"}, "url"},
		{"list parent", "streams:\n  - camera1\n", []string{"streams", "camera1"}, "url"},
		{"scalar parent", "streams: value\n", []string{"streams", "camera1"}, "url"},
		{"add to flow mapping", "streams: {camera1: old}\n", []string{"streams", "camera2"}, "new"},
		{"flow mapping comment", "streams: {} # keep\n", []string{"streams", "camera1"}, "url"},
		{"anchored mapping", "base: &base\n  url: old\ncopy: *base\n", []string{"base", "url"}, "new"},
		{"anchored value", "streams:\n  camera1: &base old\n  camera2: *base\n", []string{"streams", "camera1"}, "new"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if b, err := Patch([]byte(tt.src), tt.path, tt.value); err == nil {
				t.Fatalf("Patch() = %q, want error", b)
			}
		})
	}
}

func FuzzPatch(f *testing.F) {
	f.Add("streams:\n  camera1: old\n  camera2: safe\n")
	f.Add("streams:\n  camera1:\n  - first\n  - second\n  camera2: safe\n")
	f.Add("streams: {}\n")
	f.Fuzz(func(t *testing.T, src string) {
		if len(src) > 4096 {
			return
		}
		out, err := Patch([]byte(src), []string{"streams", "camera1"}, "patched")
		if err != nil {
			return
		}
		var got struct {
			Streams map[string]any `yaml:"streams"`
		}
		if err = Unmarshal(out, &got); err != nil {
			t.Fatalf("invalid output %q: %v", out, err)
		}
		if got.Streams["camera1"] != "patched" {
			t.Fatalf("value not set in %q", out)
		}
	})
}
