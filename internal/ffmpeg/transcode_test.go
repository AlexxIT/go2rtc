package ffmpeg

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/shell"
)

func TestTranscodeSources(t *testing.T) {
	output := &core.Codec{Name: core.CodecAAC, ClockRate: 8000, Channels: 1}
	if aacSource("ffmpeg", output) != "ffmpeg -hide_banner -v error -f s16le -ar 16000 -ac 1 -i - -c:a aac -ar 8000 -ac 1 -f adts -flush_packets 1 -#audio=pcml/16000" {
		t.Fatal("unexpected AAC command")
	}

	output = &core.Codec{Name: core.CodecELD, ClockRate: 16000, Channels: 1}
	if !strings.Contains(eldSource("ffmpeg", output), "-c:a libfdk_aac -profile:a aac_eld -frame_size 480 -b:a 24k -ar 16000 -ac 1 -f latm") {
		t.Fatal("unexpected ELD command")
	}

	if outputArgs(&core.Codec{Name: core.CodecAAC}) != "" {
		t.Fatal("unexpected transcoder result")
	}
}

// TestTranscodeAAC runs the AAC transcoder with the FFmpeg on this machine.
func TestTranscodeAAC(t *testing.T) {
	bin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	if hasEncoder(bin, "not_an_encoder") {
		t.Fatal("unexpected transcoder result")
	}
	if !hasEncoder(bin, "aac") {
		t.Fatal("unexpected transcoder result")
	}

	source := aacSource(bin, &core.Codec{Name: core.CodecAAC, ClockRate: 16000, Channels: 1})
	cmdline, _, _ := strings.Cut(source, "#")
	args := shell.QuoteSplit(cmdline)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin = bytes.NewReader(make([]byte, 32000)) // 1 s of silence
	b, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}

	prod, err := aac.Open(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	codec := prod.GetMedias()[0].Codecs[0]
	if codec.Name != core.CodecAAC {
		t.Fatal("unexpected transcoder result")
	}
	if codec.ClockRate != uint32(16000) {
		t.Fatal("unexpected transcoder result")
	}
}
