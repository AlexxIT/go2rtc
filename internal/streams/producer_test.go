package streams

import (
	"encoding/json"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestProducerMarshalJSON(t *testing.T) {
	const source = "ffmpeg:camera#raw=\"test\"\n"
	for _, tt := range []struct {
		name string
		conn core.Producer
		want string
	}{
		{"idle", nil, `{"url":"ffmpeg:camera#raw=\"test\"\n"}`},
		{"empty", &testProducer{}, `{"url":"ffmpeg:camera#raw=\"test\"\n"}`},
		{"active", &testProducer{Connection: core.Connection{Source: "exec:ffmpeg"}}, `{"source":"exec:ffmpeg","url":"ffmpeg:camera#raw=\"test\"\n"}`},
		{"existing", &testProducer{Connection: core.Connection{URL: "rtsp://camera"}}, `{"url":"rtsp://camera"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := &Producer{url: source, conn: tt.conn}
			b, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != tt.want {
				t.Fatalf("JSON = %s, want %s", b, tt.want)
			}
		})
	}
}
