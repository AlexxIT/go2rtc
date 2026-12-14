package opus

import (
	"errors"
	"io"
	"math"
	"math/rand"
	"testing"
)

func TestSILKBitrate(t *testing.T) {
	for _, name := range []string{"tone", "noise", "silence", "mixed"} {
		t.Run(name, func(t *testing.T) {
			var encoder silkEncoder
			var decoder Decoder
			var packet [silkPacketMax]byte
			var previousSample int16
			var total int
			var power, noise float64
			rng := rand.New(rand.NewSource(42))
			for frame := 0; frame < 60; frame++ {
				var src [320]int16
				for i := range src {
					x := float64(frame*320+i) / 16000
					switch name {
					case "tone":
						src[i] = int16(8000*math.Sin(2*math.Pi*220*x) + 1800*math.Sin(2*math.Pi*731*x))
					case "noise":
						src[i] = int16(rng.Intn(65536) - 32768)
					case "mixed":
						if frame%3 == 1 {
							src[i] = int16(rng.Intn(65536) - 32768)
						} else if frame%3 == 2 {
							src[i] = int16(30000 * math.Sin(2*math.Pi*440*x))
						}
					}
				}

				budget := silkPacketTarget + encoder.credit
				n, err := encoder.encode(packet[:], &src)
				if err != nil || n < 3 || n > budget || budget > silkPacketMax {
					t.Fatalf("frame %d: size %d, budget %d, err %v", frame, n, budget, err)
				}
				total += n
				if total > (frame+1)*silkPacketTarget || encoder.credit < 0 || encoder.credit > silkPacketMax-silkPacketTarget {
					t.Fatalf("frame %d: invalid bitrate credit %d, total %d", frame, encoder.credit, total)
				}

				var pcm [320]int16
				count, rate, channels, err := decoder.Decode(pcm[:], packet[:n])
				if err != nil || count != 320 || rate != 16000 || channels != 1 {
					t.Fatalf("decode: %d %d %d %v", count, rate, channels, err)
				}
				if pcm[0] != previousSample || encoder.synthesis != decoder.silk.channels[0].synthesis || encoder.gain != decoder.silk.channels[0].gain {
					t.Fatalf("frame %d: encoder and decoder history differ", frame)
				}
				for i, v := range pcm[15:] {
					x := float64(src[i+14])
					diff := x - float64(v)
					power += x * x
					noise += diff * diff
				}
				previousSample = encoder.synthesis.output[305]
			}
			if name == "silence" {
				rms := math.Sqrt(noise / (60 * 305))
				t.Logf("%.2f kbit/s, noise RMS %.2f", float64(total)*8/1200, rms)
				if rms > 2 {
					t.Fatalf("silence RMS %.2f", rms)
				}
				return
			}
			snr := 10 * math.Log10(power/noise)
			t.Logf("%.2f kbit/s, SNR %.1f dB", float64(total)*8/1200, snr)
			if snr < map[string]float64{"tone": 25, "noise": 3, "mixed": 8}[name] {
				t.Fatalf("%s SNR %.1f dB", name, snr)
			}
		})
	}
}

func TestSILKBitrateShortBuffer(t *testing.T) {
	var encoder silkEncoder
	var packet [silkPacketMax]byte
	var src [320]int16
	if _, err := encoder.encode(packet[:], &src); err != nil {
		t.Fatal(err)
	}
	before := encoder
	short := []byte{123}
	if n, err := encoder.encode(short, &src); n != 0 || !errors.Is(err, io.ErrShortBuffer) {
		t.Fatalf("short buffer: %d %v", n, err)
	}
	if short[0] != 123 || encoder != before {
		t.Fatal("short buffer changed state or output")
	}
	var want [silkPacketMax]byte
	n, err := encoder.encode(packet[:], &src)
	m, err2 := before.encode(want[:], &src)
	if err != nil || err2 != nil || n != m || packet != want || encoder != before {
		t.Fatal("retry differs from original encoding")
	}
}

func BenchmarkSILKBitrate(b *testing.B) {
	var encoder silkEncoder
	var packet [silkPacketMax]byte
	var src [320]int16
	for i := range src {
		src[i] = int16(8000 * math.Sin(2*math.Pi*220*float64(i)/16000))
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := encoder.encode(packet[:], &src); err != nil {
			b.Fatal(err)
		}
	}
}

func FuzzSILKBitrate(f *testing.F) {
	f.Add([]byte{0, 128, 255, 127})
	f.Add([]byte{0, 0})
	f.Add([]byte{255, 127, 255, 127, 0, 128})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 2 {
			return
		}
		var encoder silkEncoder
		var decoder Decoder
		var packet [silkPacketMax]byte
		var src, pcm [320]int16
		for frame := 0; frame < 2; frame++ {
			for i := range src {
				j := (frame*320 + i) % (len(data) / 2) * 2
				src[i] = int16(uint16(data[j]) | uint16(data[j+1])<<8)
			}
			n, err := encoder.encode(packet[:], &src)
			if err != nil || n > silkPacketMax {
				t.Fatalf("encode: %d %v", n, err)
			}
			if _, _, _, err = decoder.Decode(pcm[:], packet[:n]); err != nil {
				t.Fatal(err)
			}
			if encoder.synthesis != decoder.silk.channels[0].synthesis || encoder.gain != decoder.silk.channels[0].gain {
				t.Fatal("encoder and decoder history differ")
			}
		}
	})
}
