package webrtc

import (
	"context"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
	"golang.org/x/time/rate"
)

// A keyframe of a 5 Mpx camera is 100-200 packets. Sent back to back they
// leave at the speed of the local network, and a slower link on the way to the
// viewer drops everything its short queue can't hold, every time.
const (
	// pacingBytesPerSec is the rate for streams up to 16 Mbit/s (40 Mbit/s).
	pacingBytesPerSec = 40_000_000 / 8

	// pacingBurst goes out at once at this rate (~13 packets of 1200 bytes), so
	// an ordinary frame waits little: at 25 fps 2 ms with 5 Mbit/s and 13 ms
	// with 16 Mbit/s.
	pacingBurst = 16 << 10

	// pacingFactor is how much faster than its own bitrate a stream leaves, so
	// the source is not held back. The default of libwebrtc for a connection
	// without send-side bandwidth estimation, as here.
	pacingFactor = 2.5

	// pacingWindow is the time the bitrate of a stream is measured over.
	pacingWindow = 500 * time.Millisecond

	// pacingMinLost is how many packets a viewer asks for at once when a queue
	// on the way has dropped a burst. A random loss or a late packet is
	// usually 1-3.
	pacingMinLost = 5
)

// paceVideo spreads the packets of large frames over time after the viewer has
// lost a burst of packets. Until then it only measures the bitrate, because a
// good network needs no pacing, and a keyframe of 1 MB would be 0.2 s late.
//
// It blocks, so it needs a goroutine of its own, as every core.Sender has.
func paceVideo(track *Track, handler core.HandlerFunc) core.HandlerFunc {
	limiter := rate.NewLimiter(pacingBytesPerSec, pacingBurst)
	start := time.Now()
	var sent int

	return func(packet *rtp.Packet) {
		if track.lossy.Load() {
			// fails only on a packet larger than the burst
			_ = limiter.WaitN(context.Background(), len(packet.Payload))
		}
		handler(packet)

		sent += len(packet.Payload)
		if elapsed := time.Since(start); elapsed >= pacingWindow {
			bytesPerSec := float64(sent) / elapsed.Seconds()
			scale := max(1, pacingFactor*bytesPerSec/pacingBytesPerSec)
			limiter.SetLimit(rate.Limit(scale * pacingBytesPerSec))
			// the burst grows too: after a late timer only one burst can be made up
			limiter.SetBurst(int(scale * pacingBurst))
			start, sent = time.Now(), 0
		}
	}
}
