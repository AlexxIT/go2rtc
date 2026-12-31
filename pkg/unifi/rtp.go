package unifi

import (
	"encoding/binary"
	"errors"
	"math/rand/v2"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

const (
	// opusPayloadType matches RFC 7587 dynamic PT used by Protect / FFmpeg RTP output.
	opusPayloadType = 97
	opusClockRate   = 48000
	// Opus DTX (1 byte) and WebRTC muted-track digital silence (3 bytes, e.g. f8 ff fe)
	// are <= 3 bytes; real speech frames are larger.
	minOpusVoiceBytes   = 4
	defaultFrameSamples = 960 // 20 ms at 48 kHz
	talkspurtGap        = 100 * time.Millisecond
	maxTimestampGap     = 5 * time.Second
)

type micPacket struct {
	trackID   uint32
	codec     *core.Codec
	ssrc      uint32
	timestamp uint32
	payload   []byte
}

type forwarder interface {
	write(conn net.PacketConn, dst *net.UDPAddr, pkt micPacket) (int, error)
}

// rtpForwarder normalizes incoming microphone Opus RTP packets into a single
// continuous RFC 3550/7587 UDP stream for UniFi Protect talkback.
type rtpForwarder struct {
	ssrc uint32
	seq  uint16
	buf  []byte

	activeTrack uint32
	outTS       uint32
	lastInTS    uint32
	lastSSRC    uint32
	lastTime    time.Time
	hasPrev     bool
}

func newRTPForwarder() *rtpForwarder {
	return &rtpForwarder{
		ssrc: rand.Uint32(),
		seq:  uint16(rand.Uint32()),
		buf:  make([]byte, 1500),
	}
}

func (f *rtpForwarder) resetSession() {
	f.hasPrev = false
}

// write writes pkt to dst if it belongs to the active speaker and is in order.
// Returns the number of bytes written (0 when dropped/suppressed) or a write error.
func (f *rtpForwarder) write(conn net.PacketConn, dst *net.UDPAddr, pkt micPacket) (int, error) {
	if pkt.codec != nil && pkt.codec.Name != core.CodecOpus {
		return 0, nil
	}
	now := time.Now()
	marker := false

	if !f.hasPrev {
		f.activeTrack = pkt.trackID
		f.outTS = pkt.timestamp
		marker = true
		f.hasPrev = true
	} else {
		gap := now.Sub(f.lastTime)
		if pkt.trackID != f.activeTrack {
			// Stick with the current speaker until silent for switchTimeout.
			if gap < switchTimeout {
				return 0, nil
			}
			f.activeTrack = pkt.trackID
			f.outTS += wallClockStep(gap)
			marker = true
		} else if pkt.ssrc == f.lastSSRC && gap < maxTimestampGap {
			delta := int32(pkt.timestamp - f.lastInTS)
			if delta <= 0 {
				// Drop duplicate or reordered packet without advancing timestamps.
				return 0, nil
			}
			if delta < int32(maxTimestampGap/time.Second)*opusClockRate {
				f.outTS += uint32(delta)
				if gap > talkspurtGap {
					marker = true
				}
			} else {
				f.outTS += wallClockStep(gap)
				marker = true
			}
		} else {
			f.outTS += wallClockStep(gap)
			marker = true
		}
	}

	f.lastInTS = pkt.timestamp
	f.lastSSRC = pkt.ssrc
	f.lastTime = now

	need := 12 + len(pkt.payload)
	if len(f.buf) < need {
		f.buf = make([]byte, need)
	}
	b := f.buf[:need]
	b[0] = 0x80 // RFC 3550 V=2, P=0, X=0, CC=0 (strips WebRTC extensions)
	b[1] = opusPayloadType
	if marker {
		b[1] |= 0x80
	}
	binary.BigEndian.PutUint16(b[2:4], f.seq)
	binary.BigEndian.PutUint32(b[4:8], f.outTS)
	binary.BigEndian.PutUint32(b[8:12], f.ssrc)
	copy(b[12:], pkt.payload)
	f.seq++

	_ = conn.SetWriteDeadline(now.Add(core.ConnDeadline))
	return conn.WriteTo(b, dst)
}

func wallClockStep(gap time.Duration) uint32 {
	step := uint32(gap * opusClockRate / time.Second)
	if step < defaultFrameSamples {
		return defaultFrameSamples
	}
	return step
}

// TalkbackAddr validates a Protect talkback RTP/UDP URL and returns host:port.
func TalkbackAddr(s string) (string, error) {
	_, addr, err := talkbackAddr(s)
	return addr, err
}

func talkbackAddr(s string) (string, string, error) {
	if s == "" {
		return "", "", errors.New("unifi: talkback url required")
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "rtp" && u.Scheme != "udp") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return "", "", errors.New("unifi: unsupported talkback url")
	}

	host := u.Hostname()
	port, err := strconv.Atoi(u.Port())
	if err != nil || port <= 0 || port > 65535 || host == "" {
		return "", "", errors.New("unifi: unsupported talkback url")
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		return "", "", errors.New("unifi: unsupported talkback url")
	}

	return u.Scheme, net.JoinHostPort(host, strconv.Itoa(port)), nil
}
