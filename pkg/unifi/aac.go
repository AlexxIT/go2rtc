package unifi

import (
	"errors"
	"net"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
)

const defaultAACRate = 22050

// aacForwarder transcodes incoming microphone audio (e.g. G.722, G.711, PCM, or AAC)
// to mono AAC-LC ADTS frames and writes them as UDP datagrams for UniFi Protect talkback.
type aacForwarder struct {
	dstCodec *core.Codec

	activeTrack uint32
	srcCodec    *core.Codec
	handler     core.HandlerFunc
	lastTime    time.Time
	hasPrev     bool

	// per-write state (write is called synchronously from Client.Start)
	conn     net.PacketConn
	dstAddr  *net.UDPAddr
	now      time.Time
	written  int
	writeErr error
}

func newAACForwarder(sampleRate uint32) (*aacForwarder, error) {
	if sampleRate == 0 {
		sampleRate = defaultAACRate
	}
	if !aac.SupportsRate(sampleRate) {
		return nil, errors.New("unifi: unsupported aac sampling rate")
	}
	conf := aac.EncodeConfig(aac.TypeAACLC, sampleRate, 1, false)
	return &aacForwarder{dstCodec: aac.ConfigToCodec(conf)}, nil
}

func (f *aacForwarder) write(conn net.PacketConn, dst *net.UDPAddr, pkt micPacket) (int, error) {
	if pkt.codec == nil || pkt.codec.Name == core.CodecOpus {
		return 0, nil
	}
	now := time.Now()

	if !f.hasPrev {
		f.activeTrack = pkt.trackID
		f.hasPrev = true
	} else {
		gap := now.Sub(f.lastTime)
		if pkt.trackID != f.activeTrack {
			if gap < switchTimeout {
				return 0, nil
			}
			f.activeTrack = pkt.trackID
			f.handler = nil
		} else if gap > maxTimestampGap {
			// Reset encoder/resampler state after a long pause.
			f.handler = nil
		}
	}

	if f.handler == nil || f.srcCodec != pkt.codec {
		h, err := f.buildHandler(pkt.codec)
		if err != nil {
			return 0, err
		}
		f.srcCodec = pkt.codec
		f.handler = h
	}

	f.lastTime = now
	f.conn = conn
	f.dstAddr = dst
	f.now = now
	f.written = 0
	f.writeErr = nil

	f.handler(&rtp.Packet{
		Header: rtp.Header{
			Timestamp: pkt.timestamp,
			SSRC:      pkt.ssrc,
		},
		Payload: pkt.payload,
	})

	return f.written, f.writeErr
}

func (f *aacForwarder) buildHandler(src *core.Codec) (core.HandlerFunc, error) {
	writeUDP := func(pkt *rtp.Packet) {
		if len(pkt.Payload) == 0 {
			return
		}
		_ = f.conn.SetWriteDeadline(f.now.Add(core.ConnDeadline))
		n, err := f.conn.WriteTo(pkt.Payload, f.dstAddr)
		f.written += n
		if err != nil && f.writeErr == nil {
			f.writeErr = err
		}
	}

	if transcode.CanCopy(f.dstCodec, src) {
		if src.IsRTP() {
			return aac.RTPToADTS(src, writeUDP), nil
		}
		return aac.EncodeToADTS(src, writeUDP), nil
	}

	sink := aac.EncodeToADTS(f.dstCodec, writeUDP)
	h := transcode.Handler(f.dstCodec, src, sink)
	if h == nil {
		return nil, errors.New("unifi: unsupported audio transcoding from " + src.Name + " to aac")
	}
	return h, nil
}
