package streams

import (
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/ffmpeg"
)

func init() {
	// Use FFprobe-compatible metadata for all connection diagnostics, even
	// when the FFmpeg module is disabled. Install it before the API starts.
	core.CodecJSON = ffmpeg.MarshalCodec
}
