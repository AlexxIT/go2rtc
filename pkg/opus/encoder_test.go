package opus_test

import (
	"bytes"
	"errors"
	"io"
	"math"
	"slices"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/opus"
)

func TestEncoder(t *testing.T) {
	var encoder opus.Encoder
	var decoder opus.Decoder
	var src, dst [opus.EncoderFrameSamples]int16
	var packet [opus.EncoderMaxPacketSize]byte
	var total int

	for frame := 0; frame < 20; frame++ {
		for i := range src {
			x := float64(frame*len(src)+i) / opus.EncoderSampleRate
			src[i] = int16(8000*math.Sin(2*math.Pi*220*x) + 1800*math.Sin(2*math.Pi*731*x))
		}
		input := src
		for i := range packet {
			packet[i] = 0xff
		}

		n, err := encoder.Encode(packet[:], src[:])
		if err != nil || n < 3 || n > len(packet) || packet[0] != 0x48 {
			t.Fatalf("frame %d: size %d, err %v", frame, n, err)
		}
		if src != input || !bytes.Equal(packet[n:], bytes.Repeat([]byte{0xff}, len(packet)-n)) {
			t.Fatal("encoder changed input or wrote beyond packet")
		}
		total += n
		if total > (frame+1)*60 {
			t.Fatal("bitrate exceeds target")
		}

		m, rate, channels, err := decoder.Decode(dst[:], packet[:n])
		if err != nil || m != len(dst) || rate != opus.EncoderSampleRate || channels != 1 {
			t.Fatalf("decode: %d samples, %d Hz, %d channels, err %v", m, rate, channels, err)
		}
		if slices.Equal(dst[:], make([]int16, len(dst))) {
			t.Fatal("unexpected silent output")
		}
	}
}

func TestEncoderErrors(t *testing.T) {
	var encoder opus.Encoder
	var src [opus.EncoderFrameSamples]int16
	var packet [opus.EncoderMaxPacketSize]byte
	for i := range src {
		src[i] = int16(12000 * math.Sin(2*math.Pi*440*float64(i)/opus.EncoderSampleRate))
	}
	if _, err := encoder.Encode(packet[:], src[:]); err != nil {
		t.Fatal(err)
	}

	before := encoder
	for _, size := range []int{0, len(src) - 1, len(src) + 1} {
		dst := bytes.Repeat([]byte{0xa5}, len(packet))
		n, err := encoder.Encode(dst, make([]int16, size))
		if n != 0 || err == nil || !bytes.Equal(dst, bytes.Repeat([]byte{0xa5}, len(dst))) || encoder != before {
			t.Fatalf("invalid input size %d: n=%d err=%v", size, n, err)
		}
	}

	var want [opus.EncoderMaxPacketSize]byte
	n, err := before.Encode(want[:], src[:])
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{0, 1, n - 1} {
		dst := bytes.Repeat([]byte{0xa5}, len(packet))
		saved := encoder
		m, err := encoder.Encode(dst[:size], src[:])
		if m != 0 || !errors.Is(err, io.ErrShortBuffer) || !bytes.Equal(dst, bytes.Repeat([]byte{0xa5}, len(dst))) || encoder != saved {
			t.Fatalf("short output size %d: n=%d err=%v", size, m, err)
		}
	}

	// A buffer smaller than the maximum is fine if the packet fits.
	m, err := encoder.Encode(packet[:n], src[:])
	if err != nil || m != n || !bytes.Equal(packet[:m], want[:n]) || encoder != before {
		t.Fatal("retry differs from encoding without errors")
	}
}

func TestEncoderReset(t *testing.T) {
	var encoder, fresh opus.Encoder
	var src [opus.EncoderFrameSamples]int16
	var packet, want [opus.EncoderMaxPacketSize]byte
	for i := range src {
		src[i] = int16(20000 * math.Sin(2*math.Pi*440*float64(i)/opus.EncoderSampleRate))
	}
	if _, err := encoder.Encode(packet[:], src[:]); err != nil {
		t.Fatal(err)
	}
	encoder.Reset()
	if encoder != fresh {
		t.Fatal("reset did not restore zero state")
	}
	n, err := encoder.Encode(packet[:], src[:])
	m, err2 := fresh.Encode(want[:], src[:])
	if err != nil || err2 != nil || n != m || !bytes.Equal(packet[:n], want[:m]) {
		t.Fatal("reset differs from a fresh encoder")
	}
}

func BenchmarkEncoder(b *testing.B) {
	var encoder opus.Encoder
	var src [opus.EncoderFrameSamples]int16
	var packet [opus.EncoderMaxPacketSize]byte
	for i := range src {
		src[i] = int16(8000 * math.Sin(2*math.Pi*220*float64(i)/opus.EncoderSampleRate))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := encoder.Encode(packet[:], src[:]); err != nil {
			b.Fatal(err)
		}
	}
}
