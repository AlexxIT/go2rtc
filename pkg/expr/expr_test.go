package expr

import (
	"reflect"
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
	if want, got := "user:pass@192.168.1.123", v; !(reflect.DeepEqual(got, want)) {
		t.Fatalf("v = %v, want %v", got, want)
	}
}
