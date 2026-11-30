package yaml

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"go.yaml.in/yaml/v4"
)

func Unmarshal(in []byte, out any) error {
	return yaml.Unmarshal(in, out)
}

func Encode(v any, indent int) (out []byte, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			out = nil
			err = fmt.Errorf("yaml: encode: %v", recovered)
		}
	}()

	var b bytes.Buffer
	encoder := yaml.NewEncoder(&b)
	encoder.SetIndent(indent)

	if err := encoder.Encode(v); err != nil {
		return nil, err
	}

	return b.Bytes(), nil
}

var errPathNotFound = errors.New("yaml: path not exist")

func Patch(in []byte, path []string, value any) ([]byte, error) {
	if len(path) < 2 {
		return nil, errPathNotFound
	}

	root, err := decodeMapping(in)
	if err != nil {
		return nil, err
	}

	out, err := patch(in, root, path, value)
	if err != nil {
		return nil, err
	}

	if _, err := decodeMapping(out); err != nil {
		return nil, err
	}
	return out, nil
}

func patch(in []byte, parent *yaml.Node, path []string, value any) ([]byte, error) {
	last := len(path) - 1
	limit := len(in)
	var parentKey *yaml.Node

	for _, name := range path[:last] {
		if parent == nil {
			break
		}
		if parent.Kind != yaml.MappingNode || parent.Style&yaml.FlowStyle != 0 {
			return nil, errors.New("yaml: unsupported parent type")
		}
		if parent.Anchor != "" {
			return nil, errors.New("yaml: cannot edit anchored mapping")
		}

		i := keyIndex(parent, name)
		if i < 0 {
			parent = nil
			break
		}

		var err error
		if limit, err = siblingLimit(in, parent, i, limit); err != nil {
			return nil, err
		}

		parentKey, parent = parent.Content[i], parent.Content[i+1]
	}

	if parent == nil {
		if len(path) != 2 || value == nil {
			return nil, errPathNotFound
		}

		fragment, err := Encode(map[string]map[string]any{path[0]: {path[1]: value}}, 2)
		if err != nil {
			return nil, err
		}

		return splice(in, len(in), len(in), fragment), nil
	}

	if parent.Anchor != "" {
		return nil, errors.New("yaml: cannot edit anchored mapping")
	}

	name := path[last]
	switch {
	case parent.Kind == yaml.MappingNode && parent.Style&yaml.FlowStyle != 0:
		return patchFlow(in, parent, name, value)

	case parent.Kind == yaml.MappingNode && len(parent.Content) != 0:
		return patchBlock(in, parent, limit, name, value)

	case parent.Kind == yaml.ScalarNode && parent.Tag == "!!null" && parent.Value == "":
		if value == nil {
			return nil, errPathNotFound
		}

		start, err := lineOffset(in, parentKey.Line)
		if err != nil {
			return nil, err
		}

		if start >= limit {
			return nil, errors.New("yaml: invalid source range")
		}

		end := start + lineLength(in[start:limit])
		return patchEntry(in, end, end, parentKey.Column+1, name, value)

	default:
		return nil, errors.New("yaml: unsupported parent type")
	}
}

func patchBlock(in []byte, parent *yaml.Node, limit int, name string, value any) ([]byte, error) {
	i := keyIndex(parent, name)
	inserting := i < 0
	if inserting {
		if value == nil {
			return nil, errPathNotFound
		}
		i = len(parent.Content) - 2
	} else if parent.Content[i+1].Anchor != "" {
		return nil, errors.New("yaml: cannot replace anchored value")
	}

	key := parent.Content[i]

	start, err := lineOffset(in, key.Line)
	if err != nil {
		return nil, err
	}

	limit, err = siblingLimit(in, parent, i, limit)
	if err != nil {
		return nil, err
	}

	if start >= limit {
		return nil, errors.New("yaml: invalid source range")
	}

	indent := key.Column - 1
	end := entryEnd(in, start, limit, indent)
	if inserting {
		start = end
	}

	return patchEntry(in, start, end, indent, name, value)
}

func patchEntry(in []byte, start, end, indent int, name string, value any) ([]byte, error) {
	var fragment []byte
	if value != nil {
		var err error
		if fragment, err = Encode(map[string]any{name: value}, 2); err != nil {
			return nil, err
		}
		fragment = addIndent(fragment, indent)
	}
	return splice(in, start, end, fragment), nil
}

func decodeMapping(in []byte) (*yaml.Node, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(in))
	var doc yaml.Node
	if err := decoder.Decode(&doc); err != nil {
		if err == io.EOF {
			return nil, nil
		}
		return nil, err
	}

	var extra yaml.Node
	switch err := decoder.Decode(&extra); err {
	case nil:
		return nil, errors.New("yaml: multiple documents")
	case io.EOF:
	default:
		return nil, err
	}

	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("yaml: can't patch")
	}

	if err := checkMappings(root); err != nil {
		return nil, err
	}

	return root, nil
}

func checkMappings(node *yaml.Node) error {
	if node.Kind == yaml.MappingNode {
		seen := make(map[string]struct{})

		for i := 0; i < len(node.Content); i += 2 {
			key := node.Content[i]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
				return errors.New("yaml: unsupported mapping key")
			}

			if _, exists := seen[key.Value]; exists {
				return fmt.Errorf("yaml: duplicate key %q", key.Value)
			}

			seen[key.Value] = struct{}{}
		}
	}

	for _, child := range node.Content {
		if err := checkMappings(child); err != nil {
			return err
		}
	}

	return nil
}

// keyIndex works on mappings whose keys were checked by decodeMapping.
func keyIndex(mapping *yaml.Node, name string) int {
	for i := 0; i < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == name {
			return i
		}
	}
	return -1
}

func siblingLimit(in []byte, mapping *yaml.Node, i, limit int) (int, error) {
	if i+2 == len(mapping.Content) {
		return limit, nil
	}

	next, err := lineOffset(in, mapping.Content[i+2].Line)
	return min(next, limit), err
}

// Leave blank lines and comments at the end of the range in place.
func entryEnd(in []byte, start, limit, indent int) int {
	end := start
	for pos := start; pos < limit; {
		next := pos + lineLength(in[pos:limit])
		line := in[pos:next]
		content := bytes.TrimSpace(line)
		if len(content) != 0 && (content[0] != '#' || spaceIndent(line) > indent) {
			end = next
		}
		pos = next
	}
	return end
}

func patchFlow(in []byte, mapping *yaml.Node, name string, value any) ([]byte, error) {
	if len(mapping.Content) != 0 || value == nil || mapping.Tag != "!!map" {
		return nil, errors.New("yaml: unsupported flow mapping edit")
	}
	if mapping.HeadComment != "" || mapping.LineComment != "" || mapping.FootComment != "" {
		return nil, errors.New("yaml: unsupported flow mapping comment")
	}

	lineStart, err := lineOffset(in, mapping.Line)
	if err != nil {
		return nil, err
	}

	line := in[lineStart : lineStart+lineLength(in[lineStart:])]
	col := mapping.Column - 1
	if col < 0 || col > len(line) || !bytes.Equal(bytes.TrimRight(line[col:], " \t\r\n"), []byte("{}")) {
		return nil, errors.New("yaml: unsupported flow mapping edit")
	}

	if bytes.ContainsRune(line[:col], '!') {
		return nil, errors.New("yaml: unsupported tagged flow mapping")
	}

	fragment, err := Encode(map[string]any{name: value}, 2)
	if err != nil {
		return nil, err
	}

	fragment = addIndent(bytes.TrimSuffix(fragment, []byte{'\n'}), spaceIndent(line)+2)
	fragment = append([]byte{'\n'}, fragment...)
	start := lineStart + col
	return splice(in, start, start+2, fragment), nil
}

func splice(in []byte, start, end int, fragment []byte) []byte {
	if start == end && start > 0 && in[start-1] != '\n' {
		fragment = append([]byte{'\n'}, fragment...)
	}

	// In documents with mixed endings, use the first line's ending.
	if i := bytes.IndexByte(in, '\n'); i > 0 && in[i-1] == '\r' {
		fragment = bytes.ReplaceAll(fragment, []byte("\n"), []byte("\r\n"))
	}

	out := make([]byte, 0, len(in)-(end-start)+len(fragment))
	out = append(out, in[:start]...)
	out = append(out, fragment...)
	return append(out, in[end:]...)
}

func addIndent(in []byte, indent int) []byte {
	prefix := bytes.Repeat([]byte{' '}, indent)

	var out []byte
	for len(in) > 0 {
		n := lineLength(in)
		out = append(out, prefix...)
		out = append(out, in[:n]...)
		in = in[n:]
	}
	return out
}

func spaceIndent(line []byte) int {
	return len(line) - len(bytes.TrimLeft(line, " "))
}

func lineOffset(in []byte, line int) (int, error) {
	offset := 0
	for n := 1; n < line; n++ {
		i := bytes.IndexByte(in[offset:], '\n')
		if i < 0 {
			return 0, errors.New("yaml: invalid source range")
		}
		offset += i + 1
	}
	return offset, nil
}

func lineLength(in []byte) int {
	if i := bytes.IndexByte(in, '\n'); i >= 0 {
		return i + 1
	}
	return len(in)
}
