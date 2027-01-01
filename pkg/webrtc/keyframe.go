package webrtc

import (
	"errors"
	"io"
	"net"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
)

// maxRTCPReadErrors ends the RTCP read loop after this many failed reads in a row.
const maxRTCPReadErrors = 64

// rtcpReadDone reports whether err means the RTCP reader is closed for good.
func rtcpReadDone(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed)
}

// readRTCP reads RTCP from one sender until it is closed. Reading keeps Pion's
// interceptors (ex. the NACK responder) running. PLI/FIR ask the source of
// the track for a keyframe, if there is a track.
// The interceptors return a broken or too large packet as a read error: skip
// it, end only when the reader is closed or too many reads in a row failed.
func readRTCP(sender *webrtc.RTPSender) {
	track, _ := sender.Track().(*Track)

	var errs int
	b := make([]byte, 1500)
	for {
		n, _, err := sender.Read(b)
		if err != nil {
			if errs++; rtcpReadDone(err) || errs >= maxRTCPReadErrors {
				return
			}
			continue
		}
		errs = 0

		if track == nil {
			continue
		}
		pkts, _ := rtcp.Unmarshal(b[:n])
		for _, pkt := range pkts {
			switch pkt.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				track.requestKeyframe()
			}
		}
	}
}

// pliMinInterval limits how often a source is asked for a keyframe.
const pliMinInterval = 500 * time.Millisecond

// DefaultKeyframeInterval is how often an active producer is asked for a keyframe
// even without new consumers (same period as the PLI of passive producers).
const DefaultKeyframeInterval = 2 * time.Second

// rtcpWriter is the part of the PeerConnection used to send RTCP.
type rtcpWriter interface {
	WriteRTCP(pkts []rtcp.Packet) error
}

// newPLIRequester returns a keyframe handler that sends PLI for the remote SSRC.
// The handler does not block and sends at most one PLI per pliMinInterval, so
// many consumers joining at once do not flood the source.
func newPLIRequester(w rtcpWriter, ssrc uint32) func() {
	var last atomic.Int64
	return func() {
		now := time.Now().UnixNano()
		prev := last.Load()
		if now-prev < int64(pliMinInterval) || !last.CompareAndSwap(prev, now) {
			return
		}
		go func() {
			_ = w.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: ssrc}})
		}()
	}
}
