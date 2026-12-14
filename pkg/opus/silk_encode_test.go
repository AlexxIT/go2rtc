package opus

import (
	"math/rand"
	"slices"
	"testing"
)

func TestSILKEncodePulses(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for _, n := range []int{80, 128, 160, 240, 320} {
		for signal := silkInactive; signal <= silkVoiced; signal++ {
			for offset := 0; offset < 2; offset++ {
				for _, amplitude := range []int{0, 1, 16, 1023} {
					pulses := make([]int16, n)
					for i := range pulses {
						pulses[i] = int16(rng.Intn(2*amplitude+1) - amplitude)
					}
					checkSILKPulseRoundTrip(t, pulses, signal, offset)
				}
			}
		}
	}

	// Maximum representable individual pulse, with ten escape symbols.
	checkSILKPulseRoundTrip(t, []int16{-17407, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, silkUnvoiced, 0)
}

func checkSILKPulseRoundTrip(t *testing.T, pulses []int16, signal, offset int) {
	t.Helper()
	var b [1024]byte
	e := newRangeEncoder(b[:])
	if err := encodeSILKPulses(&e, pulses, signal, offset); err != nil {
		t.Fatal(err)
	}
	e.encodeUint(6, 7)
	if err := e.finish(); err != nil {
		t.Fatal(err)
	}

	d := newRangeDecoder(b[:])
	decoded := make([]int16, len(pulses))
	decodeSILKPulses(&d, decoded, signal, offset)
	if !slices.Equal(decoded, pulses) || d.decodeUint(7) != 6 || d.rng != e.rng || d.tell() != e.tell() {
		t.Fatalf("pulse round-trip failed: n=%d signal=%d offset=%d", len(pulses), signal, offset)
	}
}

func TestSILKEncodePulseErrors(t *testing.T) {
	var b [32]byte
	for _, pulses := range [][]int16{nil, {1}, make([]int16, 336), {-32768, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, {32767, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}} {
		e := newRangeEncoder(b[:])
		if err := encodeSILKPulses(&e, pulses, silkUnvoiced, 0); err == nil || e.tell() != 1 {
			t.Fatalf("invalid pulses accepted or encoder changed: %v", pulses)
		}
	}
}

func TestSILKEncodeFrame(t *testing.T) {
	for offset := 0; offset < 2; offset++ {
		var buf [256]byte
		packet := buf[:]
		packet[0] = 0x48 // SILK WB, mono, 20 ms, one frame
		e := newRangeEncoder(packet[1:])
		gains := [4]int{32, 4, 5, 3}
		lsf := silkLSFIndices{stage1: 6, stage2: [16]int8{-10, -4, 4, 10, 0, 1, -1}, interp: 4}
		var pulses [320]int16
		for i := range pulses {
			pulses[i] = int16(i%9 - 4)
		}
		if err := encodeSILKFrame(&e, gains, lsf, 2, offset, &pulses); err != nil {
			t.Fatal(err)
		}
		if err := e.finish(); err != nil {
			t.Fatal(err)
		}
		packet = packet[:1+e.pos]
		// Independently checked with libopus 1.5.2 (OPUS_GET_FINAL_RANGE).
		if want := [2]uint32{0x4d3ea000, 0x054dbaf2}[offset]; e.rng != want {
			t.Fatalf("range %#x, want %#x", e.rng, want)
		}

		d := newRangeDecoder(packet[1:])
		h := decodeSILKHeader(&d, 1, 1)
		signal, gotOffset := decodeSILKFrameType(&d, h.vad[0] != 0)
		if h.vad[0] != 1 || h.lbrr[0] != 0 || signal != silkUnvoiced || gotOffset != offset {
			t.Fatal("wrong frame header")
		}
		gotGains, _ := decodeSILKGains(&d, signal, 4, false, 0)
		if gotGains != ([4]int32{silkGainQ16(32), silkGainQ16(32), silkGainQ16(33), silkGainQ16(32)}) {
			t.Fatalf("gains %v", gotGains)
		}
		if got := decodeSILKLSF(&d, signal, true, 4); got != lsf {
			t.Fatalf("LSF indices %v", got)
		}
		if seed := d.decodeICDF([]uint8{192, 128, 64, 0}, 8); seed != 2 {
			t.Fatalf("seed %d", seed)
		}
		var decoded [320]int16
		decodeSILKPulses(&d, decoded[:], signal, offset)
		if decoded != pulses || d.rng != e.rng || d.tell() != e.tell() {
			t.Fatal("wrong frame pulses or range state")
		}
		var decoder Decoder
		var pcm [320]int16
		if n, rate, channels, err := decoder.Decode(pcm[:], packet[:]); err != nil || n != 320 || rate != 16000 || channels != 1 {
			t.Fatalf("Decode: %d %d %d %v", n, rate, channels, err)
		}
	}
}

func FuzzSILKEncodePulses(f *testing.F) {
	f.Add([]byte{0})
	f.Add([]byte{255, 0, 127, 128})
	f.Fuzz(func(t *testing.T, data []byte) {
		var pulses [320]int16
		for i, v := range data[:min(len(data), len(pulses))] {
			pulses[i] = int16(int8(v))
		}
		checkSILKPulseRoundTrip(t, pulses[:], silkUnvoiced, 0)
	})
}
