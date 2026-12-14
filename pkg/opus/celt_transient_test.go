package opus

import (
	"math"
	"math/rand"
	"testing"
)

func TestCELTTransientDetector(t *testing.T) {
	for _, rate := range []int{8000, 16000, 24000, 48000} {
		for _, channels := range []int{1, 2} {
			var d celtTransientDetector
			pcm := make([]int16, rate/50*channels)
			if d.detect(pcm, channels) {
				t.Fatal("silence detected as transient")
			}
			for i := range pcm {
				pcm[i] = int16(i%31 - 15)
			}
			if d.detect(pcm, channels) {
				t.Fatal("low-level noise detected as transient")
			}
			// A sudden onset on just the last channel must trigger both channels.
			for i := rate / 100; i < rate/50; i++ {
				pcm[i*channels+channels-1] = 12000
			}
			if !d.detect(pcm, channels) {
				t.Fatalf("missed attack at %d Hz, %d channels", rate, channels)
			}
			for i := 0; i < rate/50; i++ {
				pcm[i*channels+channels-1] = 12000
			}
			if d.detect(pcm, channels) {
				t.Fatal("sustained signal detected as transient")
			}
			clear(pcm)
			for i := 0; i < 4; i++ {
				if d.detect(pcm, channels) {
					t.Fatal("falling energy detected as transient")
				}
			}
			pcm[len(pcm)-1] = 32767
			if !d.detect(pcm, channels) {
				t.Fatal("missed isolated impulse")
			}
		}
	}
}

func TestCELTTransientSteadyTone(t *testing.T) {
	for _, hz := range []float64{50, 100, 440, 3000} {
		var d celtTransientDetector
		var pcm [960]int16
		for frame := 0; frame < 20; frame++ {
			for i := range pcm {
				pcm[i] = int16(10000 * math.Sin(2*math.Pi*hz*float64(frame*len(pcm)+i)/48000))
			}
			if d.detect(pcm[:], 1) && frame != 0 {
				t.Fatalf("steady %.0f Hz tone triggered frame %d", hz, frame)
			}
		}
	}
}

func TestCELTEncoderTransient(t *testing.T) {
	for _, rate := range []int{8000, 16000, 24000, 48000} {
		for _, channels := range []int{1, 2} {
			for _, bitrate := range []int{6000, 16000 * channels, 48000 * channels} {
				e, err := NewCELTEncoder(rate, channels, bitrate)
				if err != nil {
					t.Fatal(err)
				}
				pcm := make([]int16, e.FrameSamples())
				packet := make([]byte, e.PacketSize())
				var d Decoder
				var dst [1920]int16
				for frame := 0; frame < 4; frame++ {
					for i := range pcm {
						pcm[i] = 0
						if frame == 1 && i >= len(pcm)/2 || frame == 2 {
							pcm[i] = 10000
						}
					}
					if _, err := e.Encode(packet, pcm); err != nil {
						t.Fatal(err)
					}
					f, _ := celtFrameFromTOC(packet[0])
					r := newRangeDecoder(packet[1:])
					want := frame == 1 && bitrate >= 16000*channels
					if h := decodeCELTHeader(&r, f); h.transient != want {
						t.Fatalf("%d/%d/%d frame %d: transient = %v, want %v", rate, channels, bitrate, frame, h.transient, want)
					}
					if _, _, _, err := d.Decode(dst[:], packet); err != nil || d.finalRange != e.state.seed || d.celt.energy != e.state.energy {
						t.Fatalf("decoder mismatch: %v", err)
					}
				}
				e.Reset()
				if e.transient != (celtTransientDetector{}) {
					t.Fatal("reset retained transient detector history")
				}
			}
		}
	}
}

// A sharp noise onset should leak less energy into the preceding silence
// with short MDCT blocks. Compare with the same encoder forced to use long blocks.
func TestCELTTransientPreEcho(t *testing.T) {
	for _, bitrate := range []int{24000, 48000, 64000} {
		for _, onset := range []int{240, 360, 480, 600, 720} {
			var src [2880]int16
			r := rand.New(rand.NewSource(50))
			for j := 960 + onset; j < 1920; j++ {
				src[j] = int16(r.Intn(20001) - 10000)
			}
			var energy [2]float64
			for mode := range energy {
				e, err := NewCELTEncoder(48000, 1, bitrate)
				if err != nil {
					t.Fatal(err)
				}
				var d Decoder
				packet := make([]byte, e.PacketSize())
				var dst [2880]int16
				for i := 0; i < 3; i++ {
					pcm := src[i*960 : (i+1)*960]
					if mode == 0 {
						err = e.state.encode(packet, e.toc, pcm, false)
					} else {
						_, err = e.Encode(packet, pcm)
					}
					if err != nil {
						t.Fatal(err)
					}
					if _, _, _, err = d.Decode(dst[i*960:], packet); err != nil {
						t.Fatal(err)
					}
				}
				// The decoder introduces a 120-sample delay. Only measure samples
				// corresponding to the silence before the onset.
				for _, v := range dst[960 : 960+onset+120] {
					energy[mode] += float64(v) * float64(v)
				}
			}
			if energy[1]*2 > energy[0] {
				t.Fatalf("%d bit/s onset %d: expected at least 3 dB less pre-echo, long=%g short=%g", bitrate, onset, energy[0], energy[1])
			}
		}
	}
}
