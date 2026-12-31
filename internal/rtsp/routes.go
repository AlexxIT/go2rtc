package rtsp

import (
	"net/url"
	"strings"
)

// route maps a client-defined URL to an existing stream. It is only used for
// DESCRIBE; publishers continue to select their stream by path.
type route struct {
	Path   string            `yaml:"path" json:"path"`
	Query  map[string]string `yaml:"query" json:"query,omitempty"`
	Stream string            `yaml:"stream" json:"stream"`
}

func resolveStreamName(u *url.URL, routes []route) string {
	name := strings.TrimPrefix(u.Path, "/")
	if len(routes) == 0 {
		return name
	}

	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return name
	}

next:
	for _, route := range routes {
		if route.Path != u.Path || route.Stream == "" {
			continue
		}
		for key, value := range route.Query {
			// Missing and repeated parameters do not satisfy a rule. In
			// particular, an absent parameter is not an explicit empty value.
			values := query[key]
			if len(values) != 1 || values[0] != value {
				continue next
			}
		}
		return route.Stream
	}
	return name
}
