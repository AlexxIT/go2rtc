package streams

import (
	"strings"
	"testing"
)

func TestAppendDOTQuotesHost(t *testing.T) {
	tests := []struct {
		name string
		conn conn
		host string
	}{
		{"ipv4", conn{ID: 1, Protocol: "rtsp", RemoteAddr: "192.168.1.50:554"}, `"192.168.1.50"`},
		{"ipv6", conn{ID: 1, Protocol: "rtsp", RemoteAddr: "[fe80::1]:554"}, `"fe80::1"`},
		{"hostname", conn{ID: 1, Protocol: "rtsp", RemoteAddr: "cam.example.com:554"}, `"cam.example.com"`},
		{"pipe", conn{ID: 1, Protocol: "pipe"}, `"127.0.0.1"`},
		{"unknown", conn{ID: 1, Protocol: "rtsp"}, `"unknown"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := tt.conn

			dot := string(c.appendDOT(nil, "producer"))
			if want := tt.host + " [group=host];\n"; !strings.Contains(dot, want) {
				t.Fatalf("DOT = %q, missing %q", dot, want)
			}
			if want := tt.host + " -> 1 [label="; !strings.Contains(dot, want) {
				t.Fatalf("DOT = %q, missing %q", dot, want)
			}

			dot = string(c.appendDOT(nil, "consumer"))
			if want := "1 -> " + tt.host + " [label="; !strings.Contains(dot, want) {
				t.Fatalf("DOT = %q, missing %q", dot, want)
			}
		})
	}
}
