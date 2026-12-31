package homekit

import (
	"time"

	"github.com/pion/rtcp"
)

const (
	KeyframePLI = "pli" // RTCP Picture Loss Indication (RFC 4585)
	KeyframeFIR = "fir" // RTCP Full Intra Request (RFC 5104)

	keyframeInterval = time.Second
)

func (c *Client) hasKeyframe() bool {
	return c.Keyframe == KeyframePLI || c.Keyframe == KeyframeFIR
}

// requestKeyframe asks the camera for a keyframe with RTCP PLI or FIR.
// Requests are at least keyframeInterval apart.
func (c *Client) requestKeyframe() {
	now := time.Now()
	next := c.keyframeNext.Load()
	if now.UnixNano() < next || !c.keyframeNext.CompareAndSwap(next, now.Add(keyframeInterval).UnixNano()) {
		return
	}

	local, remote := c.videoSession.Local.SSRC, c.videoSession.Remote.SSRC

	var request rtcp.Packet

	switch c.Keyframe {
	case KeyframePLI:
		request = &rtcp.PictureLossIndication{SenderSSRC: local, MediaSSRC: remote}
	case KeyframeFIR:
		seq := uint8(c.firSeq.Add(1))
		request = &rtcp.FullIntraRequest{
			SenderSSRC: local,
			MediaSSRC:  remote,
			FIR:        []rtcp.FIREntry{{SSRC: remote, SequenceNumber: seq}},
		}
	}

	// a compound RTCP packet starts with a report (RFC 3550)
	report := &rtcp.ReceiverReport{SSRC: local}
	_, _ = c.videoSession.WriteRTCP(report, request)
}
