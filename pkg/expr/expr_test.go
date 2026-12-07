package expr

import (
	"testing"
)

func TestMatchHost(t *testing.T) {
	v, err := Eval(`
let url = "rtsp://user:pass@192.168.1.123/cam/realmonitor?...";
let host = match(url, "//[^/]+")[0][2:];
host
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := v.(string); !ok || got != "user:pass@192.168.1.123" {
		t.Fatalf("host = %v, want user:pass@192.168.1.123", v)
	}
}
