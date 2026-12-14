package opus

import (
	"bytes"
	"errors"
	"io"
	"math"
	"testing"
)

func TestCELTEncoder(t *testing.T) {
	for _, rate := range []int{8000, 16000, 24000, 48000} {
		for _, channels := range []int{1, 2} {
			for _, bitrate := range []int{6000, 24000, 48199, 48200, 510000} {
				e, err := NewCELTEncoder(rate, channels, bitrate)
				if err != nil {
					t.Fatal(err)
				}
				if e.FrameSamples() != rate/50*channels || e.PacketSize() != (bitrate+200)/400 {
					t.Fatal("unexpected frame or packet size")
				}

				pcm := make([]int16, e.FrameSamples())
				packet := make([]byte, e.PacketSize()+1)
				packet[len(packet)-1] = 123
				var d Decoder
				var decoded [1920]int16
				for frame := 0; frame < 4; frame++ {
					for i := range pcm {
						pcm[i] = int16(11000 * math.Sin(2*math.Pi*440*float64(frame*rate/50+i/channels)/float64(rate)))
					}
					if frame >= 2 {
						clear(pcm)
					}
					n, err := e.Encode(packet, pcm)
					if err != nil || n != e.PacketSize() || packet[n] != 123 {
						t.Fatalf("%d/%d/%d frame %d: %d %v", rate, channels, bitrate, frame, n, err)
					}
					h := UnmarshalHeader(packet[:n])
					if int(h.SampleRate) != rate || int(h.Channels) != channels || h.Mode != "celt" {
						t.Fatalf("unexpected header: %+v", h)
					}
					m, r, ch, err := d.Decode(decoded[:], packet[:n])
					if err != nil || m != 960*channels || r != 48000 || ch != channels || d.finalRange != e.state.seed || d.celt.energy != e.state.energy {
						t.Fatalf("%d/%d/%d frame %d: decoder mismatch: %v", rate, channels, bitrate, frame, err)
					}
				}
			}
		}
	}
}

func TestCELTEncoderUpsample(t *testing.T) {
	// The lower-rate API must match explicitly zero-stuffed, gain-compensated
	// input at 48 kHz when that input fits in int16.
	for _, rate := range []int{8000, 16000, 24000} {
		e, err := NewCELTEncoder(rate, 2, 48000)
		if err != nil {
			t.Fatal(err)
		}
		// Compare only the linear upsampling path, without pitch search.
		e.state.analysis.pitch.enabled = false
		var reference celtFrameEncoder
		var detector celtTransientDetector
		pcm := make([]int16, e.FrameSamples())
		var up [1920]int16
		var a, b [120]byte
		factor := 48000 / rate
		for frame := 0; frame < 3; frame++ {
			for i := range pcm {
				pcm[i] = int16(3000 * math.Sin(float64(frame*len(pcm)+i)*.13))
				up[(i/2)*factor*2+i%2] = pcm[i] * int16(factor)
			}
			if _, err := e.Encode(a[:], pcm); err != nil {
				t.Fatal(err)
			}
			if err := reference.encode(b[:], e.toc, up[:], detector.detect(pcm, 2)); err != nil {
				t.Fatal(err)
			}
			if a != b {
				t.Fatalf("%d Hz frame %d: upsampling changed bitstream", rate, frame)
			}
		}
	}
}

func TestCELTEncoderResetAndErrors(t *testing.T) {
	for _, p := range [][3]int{{12000, 1, 24000}, {48000, 0, 24000}, {48000, 3, 24000}, {48000, 1, 5999}, {48000, 1, 510001}} {
		if e, err := NewCELTEncoder(p[0], p[1], p[2]); err == nil || e != nil {
			t.Fatalf("accepted invalid config %v", p)
		}
	}
	var zero CELTEncoder
	if _, err := zero.Encode(nil, nil); err == nil {
		t.Fatal("accepted uninitialized encoder")
	}
	e, err := NewCELTEncoder(16000, 1, 24000)
	if err != nil {
		t.Fatal(err)
	}
	var pcm [320]int16
	for i := range pcm {
		pcm[i] = int16(i * 20)
	}
	var packet [60]byte
	if _, err := e.Encode(packet[:], pcm[:]); err != nil {
		t.Fatal(err)
	}
	first, before := packet, *e
	for _, tc := range []struct {
		src   []int16
		dst   []byte
		short bool
	}{
		{pcm[:319], packet[:], false},
		{pcm[:], packet[:59], true},
	} {
		n, err := e.Encode(tc.dst, tc.src)
		if n != 0 || err == nil || (tc.short && !errors.Is(err, io.ErrShortBuffer)) || *e != before || !bytes.Equal(packet[:], first[:]) {
			t.Fatal("failed encode changed state or output")
		}
	}
	e.Reset()
	if n, err := e.Encode(packet[:], pcm[:]); err != nil || n != len(first) || packet != first {
		t.Fatalf("reset did not restore initial bitstream: %d %v", n, err)
	}
}
