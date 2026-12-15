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
				if m == nil || len(m.Codecs) != 1 || m.Codecs[0] == nil {
					t.Fatalf("track %d: expected one codec, got %v", i, m)
				}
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
	var count int
	r.Input = aac.RTPPay(codec, func(pkt *core.Packet) {
		count++
		got = pkt
	})

	if err := tr.writeFrame(r, []byte{1, 2, 3}, 0); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("packets = %d, want 1", count)
	}
	if got == nil || got.Version != 2 || !bytes.Equal(got.Payload, []byte{0, 16, 0, 24, 1, 2, 3}) {
		t.Fatalf("invalid AAC RTP packet: %v", got)
	}
}

func TestAACADTS(t *testing.T) {
	codec := &core.Codec{Name: core.CodecAAC, ClockRate: 16000, Channels: 1, PayloadType: core.PayloadTypeRAW}
	payload := []byte{1, 2, 3}
	adts := []byte{0xff, 0xf1, 0x60, 0x40, 0, 0x1f, 0xfc}
	adts = append(adts, payload...)
	aac.WriteADTSSize(adts, uint16(len(adts)))
	crc := []byte{0xff, 0xf0, 0x60, 0x40, 0, 0x1f, 0xfc, 0, 0}
	crc = append(crc, payload...)
	aac.WriteADTSSize(crc, uint16(len(crc)))

	for _, tc := range []struct {
		name string
		data []byte
		want []byte
	}{
		{"raw", payload, payload},
		{"ADTS", adts, payload},
		{"ADTS with CRC", crc, payload},
		{"size mismatch", adts[:len(adts)-1], adts[:len(adts)-1]},
		{"short CRC header", []byte{0xff, 0xf0, 0x60, 0x40, 1, 0x1f, 0xfc, 0}, []byte{0xff, 0xf0, 0x60, 0x40, 1, 0x1f, 0xfc, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := track{codec: codec}
			r := core.NewReceiver(nil, codec)
			var got *core.Packet
			var count int
			r.Input = func(pkt *core.Packet) {
				count++
				got = pkt
			}
			if err := tr.writeFrame(r, tc.data, 1024); err != nil {
				t.Fatal(err)
			}
			if count != 1 {
				t.Fatalf("packets = %d, want 1", count)
			}
			if got == nil || got.Version != 0 || got.Timestamp != 1024 || !bytes.Equal(got.Payload, tc.want) {
				t.Fatalf("invalid AAC packet: %v", got)
			}
		})
	}
}

// TestProducerBufferedReader follows the same reader path as exec after
// format.Open has inspected the NUT signature.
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
