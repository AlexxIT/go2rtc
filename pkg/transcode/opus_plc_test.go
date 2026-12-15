package transcode

import (
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/opus"
	"github.com/pion/rtp"
)

func opusPLCTestPacket(t *testing.T, channels int) []byte {
	t.Helper()
	encoder, err := opus.NewCELTEncoder(16000, channels, 24000*channels)
	if err != nil {
		t.Fatal(err)
	}
	pcm := make([]int16, encoder.FrameSamples())
	for i := range pcm {
		pcm[i] = int16(12000 * math.Sin(2*math.Pi*200*float64(i/channels)/16000))
	}
	packet := make([]byte, encoder.PacketSize())
	n, err := encoder.Encode(packet, pcm)
	if err != nil {
		t.Fatal(err)
	}
	return packet[:n]
}

type opusPLCInput struct {
	seq     uint16
	ts      uint32
	gap     int // expected concealed duration, in 48 kHz ticks
	payload []byte
	drop    bool
	reset   bool
	fec     bool
}

// Compare automatic recovery against explicit Conceal calls, including the
// crossfade of the next good packet and the outgoing RTP timeline.
func checkOpusPLC(t *testing.T, channels int, steps []opusPLCInput) {
	t.Helper()
	src := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: uint8(channels), PayloadType: 111}
	dst := &core.Codec{Name: core.CodecPCM, ClockRate: 48000, Channels: uint8(channels), PayloadType: 112}
	decoder, err := opus.NewDecoder(48000, channels)
	if err != nil {
		t.Fatal(err)
	}
	pcm := make([]int16, 5760*channels)
	var want [][]byte
	var seq uint16
	var ts, ssrc uint32
	h := Handler(dst, src, func(p *rtp.Packet) {
		if len(want) == 0 || !bytes.Equal(p.Payload, want[0]) {
			t.Fatalf("unexpected PCM at output sequence %d: %d bytes", seq, len(p.Payload))
		}
		if p.Version != 2 || p.SequenceNumber != seq || p.Timestamp != ts || p.PayloadType != dst.PayloadType {
			t.Fatalf("unexpected RTP header: %+v, want seq=%d ts=%d", p.Header, seq, ts)
		}
		want = want[1:]
		seq++
		ts += uint32(len(p.Payload) / (2 * channels))
	})
	if h == nil {
		t.Fatal("missing handler")
	}
	for i, step := range steps {
		if step.reset {
			ssrc++
			decoder.Reset()
		}
		if step.gap != 0 {
			duration := time.Duration(step.gap) * time.Second / 48000
			var n int
			var err error
			if step.fec {
				n, err = decoder.DecodeFEC(pcm, step.payload, duration)
			} else {
				n, err = decoder.Conceal(pcm, duration)
			}
			if err != nil || n != step.gap*channels {
				t.Fatalf("recovery: %d %v", n, err)
			}
			want = append(want, encodePCM(pcm[:n]))
		}
		if !step.drop {
			n, err := decoder.Decode(pcm, step.payload)
			if err != nil {
				t.Fatalf("step %d: %v", i, err)
			}
			want = append(want, encodePCM(pcm[:n]))
		}
		p := &rtp.Packet{Header: rtp.Header{
			Version: 2, SequenceNumber: step.seq, Timestamp: step.ts, SSRC: ssrc, PayloadType: src.PayloadType,
		}, Payload: bytes.Clone(step.payload)}
		h(p)
		if len(want) != 0 {
			t.Fatalf("step %d: missing %d output packets", i, len(want))
		}
		if p.SequenceNumber != step.seq || p.Timestamp != step.ts || p.PayloadType != src.PayloadType || !bytes.Equal(p.Payload, step.payload) {
			t.Fatal("input packet was modified")
		}
	}
}

func TestOpusRTPLossDurations(t *testing.T) {
	for _, channels := range []int{1, 2} {
		packet := opusPLCTestPacket(t, channels)
		for gap := 120; gap <= 5760; gap += 120 {
			t.Run(fmt.Sprintf("%dch/%dticks", channels, gap), func(t *testing.T) {
				checkOpusPLC(t, channels, []opusPLCInput{
					{seq: 10, ts: 10000, payload: packet},
					{seq: 12, ts: 10960 + uint32(gap), gap: gap, payload: packet},
					{seq: 13, ts: 11920 + uint32(gap), payload: packet},
				})
			})
		}
	}
}

func TestOpusRTPDiscontinuities(t *testing.T) {
	packet := opusPLCTestPacket(t, 1)
	short := []byte{0xe0, 0xff, 0xfe} // 2.5 ms CELT silence
	for _, tt := range []struct {
		name  string
		steps []opusPLCInput
	}{
		{"variable durations and multiple losses", []opusPLCInput{
			{seq: 10, ts: 2000, payload: short},
			{seq: 13, ts: 3440, gap: 1320, payload: packet},
			{seq: 14, ts: 4400, payload: short},
			{seq: 16, ts: 4760, gap: 240, payload: packet},
		}},
		{"sequence and timestamp wrap", []opusPLCInput{
			{seq: 65534, ts: ^uint32(0) - 479, payload: packet},
			{seq: 0, ts: 1440, gap: 960, payload: packet},
			{seq: 65535, ts: 480, payload: packet, drop: true},
			{seq: 1, ts: 2400, payload: packet},
		}},
		{"duplicate and late", []opusPLCInput{
			{seq: 10, ts: 0, payload: packet},
			{seq: 10, ts: 0, payload: packet, drop: true},
			{seq: 12, ts: 1920, gap: 960, payload: packet},
			{seq: 11, ts: 960, payload: packet, drop: true},
			{seq: 13, ts: 2880, payload: packet},
		}},
		{"DTX and implausible gaps", []opusPLCInput{
			{seq: 10, ts: 0, payload: packet},
			{seq: 11, ts: 3840, payload: packet},  // DTX, no missing sequence
			{seq: 13, ts: 4800, payload: packet},  // no missing time
			{seq: 15, ts: 6721, payload: packet},  // not a multiple of 120
			{seq: 18, ts: 7801, payload: packet},  // too short for two packets
			{seq: 20, ts: 7681, payload: packet},  // timestamp moved backwards
			{seq: 22, ts: 14641, payload: packet}, // more than 120 ms missing
			{seq: 24, ts: 16561, gap: 960, payload: packet},
		}},
		{"malformed packets", []opusPLCInput{
			{seq: 10, ts: 0, payload: packet},
			{seq: 11, ts: 960, payload: []byte{0xff}, drop: true},
			{seq: 12, ts: 1920, gap: 960, payload: packet},
			// Valid TOC duration but missing VBR length. Recover the previous
			// loss once, even if the current packet fails to decode.
			{seq: 14, ts: 3840, gap: 960, payload: []byte{0xfa}, drop: true},
			{seq: 14, ts: 3840, payload: []byte{0xfa}, drop: true},
			{seq: 15, ts: 5760, gap: 1920, payload: packet},
		}},
		{"source change", []opusPLCInput{
			{seq: 10, ts: 0, payload: packet},
			{seq: 12, ts: 1920, gap: 960, payload: packet},
			{seq: 12, ts: 50000, reset: true, payload: packet},
			{seq: 14, ts: 51920, gap: 960, payload: packet},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) { checkOpusPLC(t, 1, tt.steps) })
	}
}

func TestOpusPLCRawInput(t *testing.T) {
	packet := opusPLCTestPacket(t, 1)
	dst := &core.Codec{Name: core.CodecPCM, ClockRate: 48000}
	for _, tt := range []struct {
		pt, version uint8
	}{
		{core.PayloadTypeRAW, 2},
		{111, 0}, // synthesized packets without RTP metadata
	} {
		src := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, PayloadType: tt.pt}
		decode := Bytes(dst, src)
		var want []byte
		var count int
		h := Handler(dst, src, func(p *rtp.Packet) {
			if !bytes.Equal(p.Payload, want) {
				t.Fatal("raw input differs from Bytes")
			}
			count++
		})
		for i := 0; i < 3; i++ {
			want = decode(packet)
			h(&rtp.Packet{Header: rtp.Header{Version: tt.version, SequenceNumber: uint16(i * 2), Timestamp: uint32(i * 1920)}, Payload: packet})
			if count != i+1 {
				t.Fatal("raw input unexpectedly recovered a loss")
			}
		}
	}
}

func TestOpusPLCReencode(t *testing.T) {
	packet := opusPLCTestPacket(t, 1)
	src := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, PayloadType: 111}
	for _, dst := range []*core.Codec{
		{Name: core.CodecPCML, ClockRate: 16000, PayloadType: 112},
		{Name: core.CodecOpus, ClockRate: 48000, PayloadType: 112},
	} {
		var count int
		var ts uint32
		h := Handler(dst, src, func(p *rtp.Packet) {
			if p.SequenceNumber != uint16(count) || p.Timestamp != ts || p.PayloadType != dst.PayloadType {
				t.Fatalf("wrong RTP header: %+v", p.Header)
			}
			if dst.Name == core.CodecOpus {
				if opus.PacketSamples(p.Payload) != 960 {
					t.Fatal("wrong Opus duration")
				}
				ts += 960
			} else {
				ts += uint32(len(p.Payload) / 2)
			}
			count++
		})
		// Lose 40 ms between two 20 ms frames. Opus output must split the
		// concealed PCM into two packets, not one packet with 40 ms of data.
		h(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: 1}, Payload: packet})
		h(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: 4, Timestamp: 2880}, Payload: packet})
		if dst.Name == core.CodecOpus {
			if count != 4 || ts != 3840 {
				t.Fatalf("Opus output: %d packets, %d ticks", count, ts)
			}
		} else if count != 3 || ts != 1280 {
			t.Fatalf("PCM output: %d packets, %d ticks", count, ts)
		}
	}
}

// Exercise actual libopus LBRR, not packets from the local encoder (which
// does not generate FEC). Compare automatic recovery against the public API.
func TestOpusRTPFEC(t *testing.T) {
	testOpusRTPFEC(t, "silk_fec")
}

func TestOpusRTPHybridFEC(t *testing.T) {
	testOpusRTPFEC(t, "hybrid_fec")
}

func TestOpusRTPStereoFEC(t *testing.T) {
	testOpusRTPFEC(t, "stereo_fec")
}

func TestOpusRTPPartialFEC(t *testing.T) {
	testOpusRTPFEC(t, "partial_fec")
}

func TestOpusRTPTrailingFEC(t *testing.T) {
	testOpusRTPFEC(t, "trailing_fec")
}

func TestOpusRTPSideFEC(t *testing.T) {
	testOpusRTPFEC(t, "side_fec")
}

func TestOpusRTPMultiFrameFEC(t *testing.T) {
	testOpusRTPFEC(t, "multi_fec")
}

func testOpusRTPFEC(t *testing.T, name string) {
	t.Helper()
	f, err := os.Open("../opus/testdata/" + name + ".json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var vs []struct {
		Rate, Ms  int
		Packets   []string
		Next      string
		Available bool
	}
	if err = json.NewDecoder(z).Decode(&vs); err != nil {
		t.Fatal(err)
	}
	decode := func(s string) []byte {
		p, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for i, v := range vs {
		for _, ch := range []int{1, 2} {
			for _, missing := range []uint16{1, 2} {
				t.Run(fmt.Sprintf("%d/%d/%d", i, ch, missing), func(t *testing.T) {
					ticks := v.Ms * 48
					steps := make([]opusPLCInput, 0, len(v.Packets)+1)
					for j, p := range v.Packets {
						steps = append(steps, opusPLCInput{seq: uint16(j), ts: uint32(j * ticks), payload: decode(p)})
					}
					// A gap of this duration could also span two shorter packets. FEC
					// is not used if two sequence numbers are missing.
					steps = append(steps, opusPLCInput{seq: uint16(len(v.Packets)) + missing, ts: uint32((len(v.Packets) + 1) * ticks), gap: ticks, payload: decode(v.Next), fec: v.Available && missing == 1})
					checkOpusPLC(t, ch, steps)
				})
			}
		}
	}
}
