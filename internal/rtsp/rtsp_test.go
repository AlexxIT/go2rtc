package rtsp

import "testing"

func TestRTSPLocation(t *testing.T) {
	oldPort := Port
	Port = "18554"
	t.Cleanup(func() { Port = oldPort })

	for _, tt := range []struct {
		source string
		want   string
	}{
		{"rtsp:camera", "rtsp://127.0.0.1:18554/camera"},
		{"rtsp:test/camera", "rtsp://127.0.0.1:18554/test%2Fcamera"},
		{"rtsp:test%2Fcamera", "rtsp://127.0.0.1:18554/test%252Fcamera"},
		{"rtsp:camera#backchannel=0", "rtsp://127.0.0.1:18554/camera#backchannel=0"},
		{"rtsp://example.com/stream", ""},
		{"rtsp://example.com/stream#backchannel=0", ""},
		{"rtsp:", ""},
	} {
		t.Run(tt.source, func(t *testing.T) {
			got, err := rtspLocation(tt.source)
			if err != nil || got != tt.want {
				t.Fatalf("location = %q, error = %v, want %q", got, err, tt.want)
			}
		})
	}
}
