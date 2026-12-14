package opus_test

import (
	"compress/gzip"
	"encoding/binary"
	"io"
	"math"
	"math/rand"
	"os"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/opus"
)

func TestSILKSpeechQuality(t *testing.T) {
	src := silkSpeechPCM(t)

	// These are regression floors, not speech quality acceptance criteria.
	// Keep a margin below the measured SNR of these two fixed inputs.
	t.Run("speech", func(t *testing.T) {
		if snr := silkQualityRoundTrip(t, src); snr < 8 {
			t.Fatalf("speech SNR %.2f dB", snr)
		}
	})
	t.Run("background_noise", func(t *testing.T) {
		// Add deterministic low-frequency noise at 10 dB input SNR.
		rng := rand.New(rand.NewSource(42))
		noise := make([]float64, len(src))
		var state, signalPower, noisePower float64
		for i, v := range src {
			state = 0.95*state + rng.NormFloat64()
			noise[i] = state
			signalPower += float64(v) * float64(v)
			noisePower += state * state
		}
		scale := math.Sqrt(signalPower / (10 * noisePower))
		mixed := make([]int16, len(src))
		for i, v := range src {
			mixed[i] = int16(min(32767, max(-32768, float64(v)+scale*noise[i])))
		}
		if snr := silkQualityRoundTrip(t, mixed); snr < 8 {
			t.Fatalf("noisy speech SNR %.2f dB", snr)
		}
	})

	// Optional real recordings are kept outside the repository. Input is
	// signed 16-bit little-endian mono PCM at 16000 Hz, without a WAV header.
	if path := os.Getenv("OPUS_TEST_PCM"); path != "" {
		t.Run("external", func(t *testing.T) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			silkQualityRoundTrip(t, silkQualityPCM(t, data))
		})
	}
}

func silkQualityPCM(t testing.TB, data []byte) []int16 {
	t.Helper()
	if len(data)%2 != 0 || len(data) < 2*opus.EncoderFrameSamples {
		t.Fatal("expected at least one complete PCM frame")
	}
	// Ignore the incomplete final frame of a recording.
	src := make([]int16, len(data)/2/opus.EncoderFrameSamples*opus.EncoderFrameSamples)
	for i := range src {
		src[i] = int16(binary.LittleEndian.Uint16(data[2*i:]))
	}
	return src
}

func silkQualityRoundTrip(t *testing.T, src []int16) float64 {
	t.Helper()
	var encoder opus.Encoder
	var decoder opus.Decoder
	var packet [opus.EncoderMaxPacketSize]byte
	var dst [opus.EncoderFrameSamples]int16
	var total int
	var signal, noise float64

	for i := 0; i < len(src); i += len(dst) {
		n, err := encoder.Encode(packet[:], src[i:i+len(dst)])
		if err != nil || n < 3 || n > len(packet) {
			t.Fatalf("frame %d: size %d, err %v", i/len(dst), n, err)
		}
		total += n
		if total > (i/len(dst)+1)*60 {
			t.Fatal("bitrate exceeds 24 kbit/s")
		}
		m, rate, channels, err := decoder.Decode(dst[:], packet[:n])
		if err != nil || m != len(dst) || rate != opus.EncoderSampleRate || channels != 1 {
			t.Fatalf("decode: %d samples, %d Hz, %d channels, err %v", m, rate, channels, err)
		}

		// Native SILK mono output has a one-sample delay, also across
		// packet boundaries. Compare all remaining aligned samples.
		for j, v := range dst {
			if i+j == 0 {
				continue
			}
			x := float64(src[i+j-1])
			diff := x - float64(v)
			signal += x * x
			noise += diff * diff
		}
	}
	if signal == 0 {
		t.Fatal("quality input is silent")
	}
	snr := 10 * math.Log10(signal/noise)
	t.Logf("%.2f kbit/s, SNR %.2f dB, %d frames", float64(total)*8*opus.EncoderSampleRate/float64(len(src))/1000, snr, len(src)/len(dst))
	return snr
}

func silkSpeechPCM(t testing.TB) []int16 {
	t.Helper()
	f, err := os.Open("testdata/silk_speech.pcm.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	data, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return silkQualityPCM(t, data)

}

func BenchmarkEncoderSpeech(b *testing.B) {
	src := silkSpeechPCM(b)
	var encoder opus.Encoder
	var packet [opus.EncoderMaxPacketSize]byte
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		frame := i % (len(src) / opus.EncoderFrameSamples)
		if frame == 0 {
			encoder.Reset()
		}
		start := frame * opus.EncoderFrameSamples
		if _, err := encoder.Encode(packet[:], src[start:start+opus.EncoderFrameSamples]); err != nil {
			b.Fatal(err)
		}
	}
}
