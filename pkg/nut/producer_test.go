package nut

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
)

// TestProducer checks track discovery and delivery from real NUT fixtures,
// including independent streams with the same codec, sequence numbers,
// PCM/G.722 timestamp continuity and normalized H.264 payloads.
func TestProducer(t *testing.T) {
	for _, tc := range []struct {
		name   string
		codecs []string
	}{
		{"multi", []string{core.CodecH264, core.CodecG722, core.CodecOpus}},
		{"avc1", []string{core.CodecH264}},
		// Equal codec formats must still be exposed as separate tracks.
		{"same-codec", []string{core.CodecPCMA, core.CodecPCMA}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := os.ReadFile("testdata/" + tc.name + ".nut")
			if err != nil {
				t.Fatal(err)
			}

			p, err := Open(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Medias) != len(tc.codecs) {
				t.Fatalf("medias: %v", p.Medias)
			}

			counts := make([]int, len(tc.codecs))
			timestamps := make([]uint32, len(tc.codecs))
			for i, m := range p.Medias {
				c := m.Codecs[0]
				if c.Name != tc.codecs[i] {
					t.Fatalf("codec: %v", c)
				}
				if c.Name == core.CodecH264 && !strings.Contains(c.FmtpLine, "sprop-parameter-sets=") {
					t.Fatalf("fmtp: %s", c.FmtpLine)
				}
				r, err := p.GetTrack(m, c)
				if err != nil {
					t.Fatal(err)
				}
				var version uint8
				if c.IsRTP() {
					version = 2
				}
				r.Input = func(pkt *core.Packet) {
					if pkt.Version != version {
						t.Errorf("track %d version: %d != %d", i, pkt.Version, version)
					}
					if pkt.SequenceNumber != uint16(counts[i]) {
						t.Errorf("track %d sequence: %d", i, pkt.SequenceNumber)
					}
					if c.Name == core.CodecPCMA || c.Name == core.CodecG722 {
						if len(pkt.Payload) > int(c.ClockRate)/50 {
							t.Errorf("oversized audio: %d", len(pkt.Payload))
						}
						if counts[i] > 0 && pkt.Timestamp != timestamps[i] {
							t.Errorf("track %d timestamp: %d != %d", i, pkt.Timestamp, timestamps[i])
						}
						timestamps[i] = pkt.Timestamp + uint32(len(pkt.Payload))
					}
					if c.Name == core.CodecH264 && len(annexb.NormalizeAVCC(pkt.Payload, 1)) == 0 {
						t.Error("invalid AVCC")
					}
					counts[i]++
				}
			}

			if err = p.Start(); err != io.EOF {
				t.Fatal(err)
			}

			for i, n := range counts {
				if n == 0 {
					t.Errorf("empty track %d", i)
				}
			}
		})
	}
}

// TestAACRTP verifies that the AAC payloader adds AU headers to NUT payloads.
func TestAACRTP(t *testing.T) {
	codec := audioStreamCodec(Stream{
		Tag: "\xff\x00", SampleRate: 16000, Channels: 1,
		Extra: []byte{0x14, 0x08},
	})
	if codec == nil {
		t.Fatal("unsupported AAC codec")
	}

	tr := track{codec: codec}
	r := core.NewReceiver(nil, codec)
	var got *core.Packet
	r.Input = aac.RTPPay(func(pkt *core.Packet) {
		got = pkt
	})

	if err := tr.writeFrame(r, []byte{1, 2, 3}, 0); err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Version != 2 || !bytes.Equal(got.Payload, []byte{0, 16, 0, 24, 1, 2, 3}) {
		t.Fatalf("invalid AAC RTP packet: %v", got)
	}
}

// TestG711CodecTags verifies the FourCC aliases used for A-law and mu-law
// audio, preserving their clock rate and channel count.
func TestG711CodecTags(t *testing.T) {
	for _, tc := range []struct {
		tag, name string
	}{
		{"ALAW", core.CodecPCMA},
		{"ULAW", core.CodecPCMU},
	} {
		codec := audioStreamCodec(Stream{Class: classAudio, Tag: tc.tag, SampleRate: 8000, Channels: 1})
		if codec == nil || codec.Name != tc.name || codec.ClockRate != 8000 || codec.Channels != 1 {
			t.Fatalf("%s: %v", tc.tag, codec)
		}
	}
}

// TestRawSizeBounds checks an ordinary planar frame and an extreme size
// that would overflow a signed 32-bit pixel count.
func TestRawSizeBounds(t *testing.T) {
	if got := rawSize(Stream{Tag: "I420", Width: 1920, Height: 1080}); got != 3110400 {
		t.Fatalf("size=%d", got)
	}
	if got := rawSize(Stream{Tag: "444P", Width: 65535, Height: 65535}); got != 0 {
		t.Fatalf("accepted oversized raw frame: %d", got)
	}
}

// TestRawSize covers supported subsampling layouts, odd dimensions and
// the maximum permitted raw payload size.
func TestRawSize(t *testing.T) {
	for _, tc := range []struct {
		tag           string
		width, height uint16
		want          int
	}{
		{"I420", 3840, 2160, 12441600},
		{"I420", 65535, 65535, 0},
		{"I420", 1921, 1080, 0},
		{"Y42B", 1920, 1080, 4147200},
		{"444P", 8192, 8192, 0},
		{"Y800", 8192, 8192, maxFrame},
		{"Y800", 8192, 8193, 0},
	} {
		if got := rawSize(Stream{Tag: tc.tag, Width: tc.width, Height: tc.height}); got != tc.want {
			t.Fatalf("%+v: %d", tc, got)
		}
	}
}

// TestProducerBufferedReader follows the same reader path as exec after
// magic has inspected the NUT signature.
func TestProducerBufferedReader(t *testing.T) {
	b, err := os.ReadFile("testdata/multi.nut")
	if err != nil {
		t.Fatal(err)
	}
	src := &testNUTTransport{Reader: bytes.NewReader(b)}
	rd := core.NewTimeoutReaderSize(src, 0, core.BufferSize)
	if b, err := rd.Peek(4); err != nil || string(b) != Signature {
		t.Fatalf("signature: %q, %v", b, err)
	}
	p, err := Open(rd)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	if p.demuxer.rd != rd.Reader {
		t.Fatal("NUT allocated a second read buffer")
	}
	if p.Transport != rd {
		t.Fatal("NUT lost the original transport")
	}
	if err = p.Start(); err != io.EOF || p.Recv == 0 {
		t.Fatalf("stream read: %v, bytes=%d", err, p.Recv)
	}
	if err = p.Stop(); err != nil || !src.closed {
		t.Fatalf("close not forwarded: %v", err)
	}
}

type testNUTTransport struct {
	*bytes.Reader
	closed bool
}

func (r *testNUTTransport) Close() error {
	r.closed = true
	return nil
}

func (r *testNUTTransport) SetReadDeadline(time.Time) error { return nil }
