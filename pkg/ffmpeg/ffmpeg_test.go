package ffmpeg

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/shell"
)

func TestBinWithSpaces(t *testing.T) {
	args := Args{
		Bin:    `C:\Program Files\Symcon\ffmpeg.exe`,
		Global: "-hide_banner",
		Input:  "-i rtsp://example.com",
		Output: "-f mjpeg -",
	}

	s := args.String()
	if got := s; got != `"C:\Program Files\Symcon\ffmpeg.exe" -hide_banner -i rtsp://example.com -f mjpeg -` {
		t.Fatalf("s = %q, want %q", got, `"C:\Program Files\Symcon\ffmpeg.exe" -hide_banner -i rtsp://example.com -f mjpeg -`)
	}

	// shell.QuoteSplit is how internal/exec parses this string back
	split := shell.QuoteSplit(s)
	if got := split[0]; got != `C:\Program Files\Symcon\ffmpeg.exe` {
		t.Fatalf("split[0] = %q, want %q", got, `C:\Program Files\Symcon\ffmpeg.exe`)
	}
	if got := split[1]; got != "-hide_banner" {
		t.Fatalf("split[1] = %q, want %q", got, "-hide_banner")
	}
}
