package ffmpeg

import (
	"encoding/json"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestCodecInfo(t *testing.T) {
	codec := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	b, err := json.Marshal(CodecInfo(codec))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"codec_name":"g722","codec_type":"audio","sample_rate":16000}`; string(b) != want {
		t.Fatalf("CodecInfo() = %s, want %s", b, want)
	}
}
