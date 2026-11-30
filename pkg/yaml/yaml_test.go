package yaml

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	yaml4 "go.yaml.in/yaml/v4"
)

func TestPatch(t *testing.T) {
	longURL := "rtsp://example.test/" + strings.Repeat("segment/", 100)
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
			name:   "replace nested value",
			src:    "homekit:\n  camera1:\n    name: old\n    pin: 1234\n",
			path:   []string{"homekit", "camera1", "name"},
			value:  "new",
			expect: "homekit:\n  camera1:\n    name: new\n    pin: 1234\n",
		},
		{
			name:   "replace with mapping",
			src:    "streams:\n  camera1: old\n",
			path:   []string{"streams", "camera1"},
			value:  map[string]any{"url": "new", "rtsp": true},
			expect: "streams:\n  camera1:\n    rtsp: true\n    url: new\n",
		},
		{
			name:   "append sibling in nested mapping",
			src:    "homekit:\n  camera1:\n    name: cam\n  camera2:\n    name: other\n",
			path:   []string{"homekit", "camera1", "pin"},
			value:  "1234",
			expect: "homekit:\n  camera1:\n    name: cam\n    pin: \"1234\"\n  camera2:\n    name: other\n",
		},
		{
			name:   "append to empty mapping value",
			src:    "streams:\n  camera1:\n",
			path:   []string{"streams", "camera1"},
			value:  "url1",
			expect: "streams:\n  camera1: url1\n",
		},
		{
			name:   "add missing top level parent",
			src:    "streams: {}\n",
			path:   []string{"homekit", "camera1"},
			value:  "url",
			expect: "streams: {}\nhomekit:\n  camera1: url\n",
		},
		{
			name:   "comments",
			src:    "# keep this comment\nstreams:\n  camera1: old # replaced inline comment\n  camera2: safe # keep this entry\n",
			path:   []string{"streams", "camera1"},
			value:  "new",
			expect: "# keep this comment\nstreams:\n  camera1: new\n  camera2: safe # keep this entry\n",
		},
		{
			name:   "multiline scalar",
			src:    "streams:\n  camera1: |-\n    first line\n    second line\n  camera2: safe\n",
			path:   []string{"streams", "camera1"},
			value:  "replacement",
			expect: "streams:\n  camera1: replacement\n  camera2: safe\n",
		},
		{
			name:   "four space indentation",
			src:    "streams:\n    camera1: old\n    camera2: safe\n",
			path:   []string{"streams", "camera1"},
			value:  "new",
			expect: "streams:\n    camera1: new\n    camera2: safe\n",
		},
		{
			name:   "replace flow sequence with block sequence",
			src:    "streams:\n  camera1: [old, older]\n  camera2: safe\n",
			path:   []string{"streams", "camera1"},
			value:  []string{"new", "newer"},
			expect: "streams:\n  camera1:\n    - new\n    - newer\n  camera2: safe\n",
		},
		{
			name:   "anchors and aliases",
			src:    "defaults: &base\n  url: old\nstreams:\n  camera1: *base\n  camera2: *base\n",
			path:   []string{"streams", "camera1"},
			value:  "new",
			expect: "defaults: &base\n  url: old\nstreams:\n  camera1: new\n  camera2: *base\n",
		},
		{
			name:   "unicode",
			src:    "streams:\n  камера: старое\n  запасная: оставить\n",
			path:   []string{"streams", "камера"},
			value:  "новое значение",
			expect: "streams:\n  камера: новое значение\n  запасная: оставить\n",
		},
		{
			name:   "crlf",
			src:    "streams:\r\n  camera1: old\r\n  camera2: safe\r\n",
			path:   []string{"streams", "camera1"},
			value:  "new",
			expect: "streams:\r\n  camera1: new\r\n  camera2: safe\r\n",
		},
		{
			name:   "bom",
			src:    "\uFEFFstreams:\n  camera1: old\n  camera2: safe\n",
			path:   []string{"streams", "camera1"},
			value:  "new",
			expect: "\uFEFFstreams:\n  camera1: new\n  camera2: safe\n",
		},
		{
			name:   "empty value",
			src:    "streams:\n  camera1:\n  camera2: safe\n",
			path:   []string{"streams", "camera1"},
			value:  "filled",
			expect: "streams:\n  camera1: filled\n  camera2: safe\n",
		},
		{
			name:   "long url",
			src:    "streams:\n  camera1: old\n  camera2: safe\n",
			path:   []string{"streams", "camera1"},
			value:  longURL,
			expect: "streams:\n  camera1: " + longURL + "\n  camera2: safe\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := Patch([]byte(tt.src), tt.path, tt.value)
			require.NoError(t, err)
			require.Equal(t, tt.expect, string(b))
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
		{name: "empty path", src: "streams: {}", value: "url"},
		{name: "one part path", src: "streams: {}", path: []string{"streams"}, value: "url"},
		{name: "missing nested parent", src: "homekit: {}", path: []string{"homekit", "camera1", "name"}, value: "cam"},
		{name: "scalar root", src: "hello", path: []string{"streams", "camera1"}, value: "url"},
		{name: "invalid yaml", src: "streams: [", path: []string{"streams", "camera1"}, value: "url"},
		{name: "unencodable value", src: "streams: {}", path: []string{"streams", "camera1"}, value: func() {}},
		{name: "duplicate keys", src: "streams:\n  camera1: old\n  camera1: duplicate\n", path: []string{"streams", "camera1"}, value: "new"},
		{name: "multiple documents", src: "streams: {}\n---\nother: value\n", path: []string{"streams", "camera1"}, value: "url"},
		{name: "complex key", src: "? [complex]\n: value\n", path: []string{"streams", "camera1"}, value: "url"},
		{name: "sequence parent", src: "streams:\n  - camera1\n", path: []string{"streams", "camera1"}, value: "url"},
		{name: "non-null scalar parent", src: "streams: value\n", path: []string{"streams", "camera1"}, value: "url"},
		{name: "non-empty flow insertion", src: "streams: {camera1: old, camera2: safe}\n", path: []string{"streams", "camera3"}, value: "new"},
		{name: "root flow", src: "{streams: {}}\n", path: []string{"streams", "camera1"}, value: "url"},
		{name: "nested null intermediate", src: "homekit:\n  camera1:\n", path: []string{"homekit", "camera1", "pairings", "id"}, value: "new"},
		{name: "flow inline comment", src: "streams: {} # keep comment\n", path: []string{"streams", "camera1"}, value: "url"},
		{name: "anchored mapping edit", src: "defaults: &base\n  url: old\ncopy: *base\n", path: []string{"defaults", "url"}, value: "new"},
		{name: "anchored value replace", src: "streams:\n  camera1: &base old\n  camera2: *base\n", path: []string{"streams", "camera1"}, value: "new"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Patch([]byte(tt.src), tt.path, tt.value)
			require.Error(t, err)
		})
	}
}

func TestPatchSafeRangesAndFlow(t *testing.T) {
	tests := []struct {
		name, src string
		path      []string
		value     any
		want      string
	}{
		{name: "indentless sequence replace", src: "streams:\n  camera1:\n  - rtsp://first\n  - rtsp://second\n  camera2: rtsp://other\n", path: []string{"streams", "camera1"}, value: "new", want: "streams:\n  camera1: new\n  camera2: rtsp://other\n"},
		{name: "indentless sequence delete", src: "streams:\n  camera1:\n  - rtsp://first\n  - rtsp://second\n  camera2: rtsp://other\n", path: []string{"streams", "camera1"}, value: nil, want: "streams:\n  camera2: rtsp://other\n"},
		{name: "empty flow insertion", src: "streams: {}\n", path: []string{"streams", "camera1"}, value: "url", want: "streams: \n  camera1: url\n"},
		{name: "flow value replacement", src: "streams:\n  camera1: [old, older]\n  camera2: safe\n", path: []string{"streams", "camera1"}, value: "new", want: "streams:\n  camera1: new\n  camera2: safe\n"},
		{name: "unicode key", src: "streams:\n  камера: старое\n  запасная: оставить\n", path: []string{"streams", "камера"}, value: "новое", want: "streams:\n  камера: новое\n  запасная: оставить\n"},
		{name: "BOM first line", src: "\uFEFFstreams:\n  camera1: old\n", path: []string{"streams", "camera1"}, value: "new", want: "\uFEFFstreams:\n  camera1: new\n"},
		{name: "EOF insertion", src: "streams:\n  camera1: old", path: []string{"streams", "camera2"}, value: "new", want: "streams:\n  camera1: old\n  camera2: new\n"},
		{name: "EOF insertion with CRLF", src: "streams:\r\n  camera1: old", path: []string{"streams", "camera2"}, value: "new", want: "streams:\r\n  camera1: old\r\n  camera2: new\r\n"},
		{name: "EOF insertion into implicit null", src: "streams:", path: []string{"streams", "camera1"}, value: "new", want: "streams:\n  camera1: new\n"},
		{name: "BOM only append", src: "\uFEFF", path: []string{"streams", "camera1"}, value: "new", want: "\uFEFF\nstreams:\n  camera1: new\n"},
		{name: "mixed endings", src: "streams:\r\n  camera1: old\n  camera2: safe\r\n", path: []string{"streams", "camera1"}, value: "new", want: "streams:\r\n  camera1: new\r\n  camera2: safe\r\n"},
		{name: "unusual indentation", src: "streams:\n    camera1: old\n    camera2: safe\n", path: []string{"streams", "camera1"}, value: "new", want: "streams:\n    camera1: new\n    camera2: safe\n"},
		{name: "preserve sibling comment", src: "streams:\n  camera1: old\n  # belongs to camera2\n  camera2: safe\n", path: []string{"streams", "camera1"}, value: "new", want: "streams:\n  camera1: new\n  # belongs to camera2\n  camera2: safe\n"},
		{name: "preserve trailing comment on replace", src: "streams:\n  camera1: old\n# trailing comment\n\n", path: []string{"streams", "camera1"}, value: "new", want: "streams:\n  camera1: new\n# trailing comment\n\n"},
		{name: "preserve trailing comment on delete", src: "streams:\n  camera1: old\n# trailing comment\n", path: []string{"streams", "camera1"}, value: nil, want: "streams:\n# trailing comment\n"},
		{name: "block scalar comment content", src: "streams:\n  camera1: |\n    first\n    # literal content\n# trailing comment\n", path: []string{"streams", "camera1"}, value: "new", want: "streams:\n  camera1: new\n# trailing comment\n"},
		{name: "preserve ancestor sibling comment", src: "root:\n  child:\n    name: old\n  # belongs to next\n  next: safe\n", path: []string{"root", "child", "name"}, value: "new", want: "root:\n  child:\n    name: new\n  # belongs to next\n  next: safe\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Patch([]byte(tt.src), tt.path, tt.value)
			require.NoError(t, err)
			require.Equal(t, tt.want, string(got))
		})
	}
}

func FuzzPatch(f *testing.F) {
	f.Add("streams:\n  camera1: old\n  camera2: safe\n")
	f.Add("streams:\n  camera1:\n  - first\n  - second\n  camera2: safe\n")
	f.Add("streams: {}\n")
	f.Fuzz(func(t *testing.T, src string) {
		if len(src) > 4096 {
			t.Skip()
		}
		out, err := Patch([]byte(src), []string{"streams", "camera1"}, "patched")
		if err != nil {
			require.Nil(t, out)
			return
		}
		var doc yaml4.Node
		require.NoError(t, yaml4.Unmarshal(out, &doc))
	})
}

func TestPatchOutputIsValidYAML(t *testing.T) {
	out, err := Patch([]byte("streams:\n  camera1: old\n"), []string{"streams", "camera1"}, map[string]any{
		"url":  "rtsp://user:pass@example.test/stream",
		"tags": []string{"front door", "outdoor"},
	})
	require.NoError(t, err)

	var got map[string]any
	require.NoError(t, Unmarshal(out, &got))
	require.Equal(t, "rtsp://user:pass@example.test/stream", got["streams"].(map[string]any)["camera1"].(map[string]any)["url"])
	require.Equal(t, []any{"front door", "outdoor"}, got["streams"].(map[string]any)["camera1"].(map[string]any)["tags"])
}

type nodeShape struct {
	Kind   yaml4.Kind
	Value  string
	Line   int
	Column int
}

func flattenNode(node *yaml4.Node, out *[]nodeShape) {
	*out = append(*out, nodeShape{Kind: node.Kind, Value: node.Value, Line: node.Line, Column: node.Column})
	for _, child := range node.Content {
		flattenNode(child, out)
	}
}

func TestNodeStructureV4(t *testing.T) {
	const src = "root:\n  list:\n    - first\n    - second\n"
	var doc yaml4.Node
	require.NoError(t, yaml4.Unmarshal([]byte(src), &doc))

	var got []nodeShape
	flattenNode(&doc, &got)
	require.Equal(t, []nodeShape{
		{Kind: yaml4.DocumentNode, Line: 1, Column: 1},
		{Kind: yaml4.MappingNode, Line: 1, Column: 1},
		{Kind: yaml4.ScalarNode, Value: "root", Line: 1, Column: 1},
		{Kind: yaml4.MappingNode, Line: 2, Column: 3},
		{Kind: yaml4.ScalarNode, Value: "list", Line: 2, Column: 3},
		{Kind: yaml4.SequenceNode, Line: 3, Column: 5},
		{Kind: yaml4.ScalarNode, Value: "first", Line: 3, Column: 7},
		{Kind: yaml4.ScalarNode, Value: "second", Line: 4, Column: 7},
	}, got)
}

func TestNodeParsingV4(t *testing.T) {
	tests := []struct {
		name string
		src  string
	}{
		{name: "comments and multiline", src: "# head\nroot: |+ # line\n  first\n  second\n\n# foot\n"},
		{name: "flow collections", src: "root: {list: [one, two], empty: []}\n"},
		{name: "unicode", src: "\u043a\u043b\u044e\u0447:\n  \u0437\u043d\u0430\u0447\u0435\u043d\u0438\u0435: \u6771\u4eac \U0001f6f0\ufe0f\n"},
		{name: "crlf", src: "root:\r\n  list: [one, two]\r\n"},
		{name: "bom", src: "\uFEFFroot: value\n"},
		{name: "empty values", src: "empty: null\nblank:\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var doc yaml4.Node
			require.NoError(t, yaml4.Unmarshal([]byte(tt.src), &doc))
			require.Equal(t, yaml4.DocumentNode, doc.Kind)
			require.Len(t, doc.Content, 1)
			require.NotEmpty(t, doc.Content[0].Content)
		})
	}
}

func TestNodeAnchorsAndAliasesV4(t *testing.T) {
	var doc yaml4.Node
	require.NoError(t, yaml4.Unmarshal([]byte("defaults: &base\n  url: rtsp://example.test\ncopy: *base\n"), &doc))

	mapping := doc.Content[0]
	anchorValue := mapping.Content[1]
	aliasValue := mapping.Content[3]
	require.Equal(t, "base", anchorValue.Anchor)
	require.Equal(t, yaml4.AliasNode, aliasValue.Kind)
	require.NotNil(t, aliasValue.Alias)
	require.Equal(t, "base", aliasValue.Alias.Anchor)
}

func TestInvalidYAMLParsingV4(t *testing.T) {
	for _, src := range []string{"root: [", "root: value\n  invalid: indent\n", "root: *undefined\n"} {
		t.Run(src, func(t *testing.T) {
			var doc yaml4.Node
			require.Error(t, yaml4.Unmarshal([]byte(src), &doc))
		})
	}
}
