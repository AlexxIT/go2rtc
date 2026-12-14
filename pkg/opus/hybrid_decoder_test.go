package opus

import (
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
)

type hybridVector struct {
	Packet string
	PCM    []int16
	RNG    uint32
}

// Generated with libopus 1.5.2 in forced Hybrid mode at 32-80 kbps.
// Covers SWB/FB, mono/stereo, 10/20 ms, tones, noise and silence.
func hybridVectors(t testing.TB) (seqs [][]hybridVector) {
	f, err := os.Open("testdata/hybrid_decoder.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	if err := json.NewDecoder(z).Decode(&seqs); err != nil {
		t.Fatal(err)
	}
	return seqs
}

func TestDecoderHybrid(t *testing.T) {
	seqs := hybridVectors(t)
	for j, seq := range seqs {
		var d Decoder
		var signal, noise float64
		for i, v := range seq {
			p, err := hex.DecodeString(v.Packet)
			if err != nil {
				t.Fatal(err)
			}
			pcm := make([]int16, len(v.PCM))
			n, rate, ch, err := d.Decode(pcm, p)
			if err != nil || n != len(pcm) || rate != 48000 || ch != int(parseChannels(p[0]>>2&1)) {
				t.Fatalf("seq %d frame %d: %d %d %d %v", j, i, n, rate, ch, err)
			}
			if d.celt.seed != v.RNG {
				t.Fatalf("seq %d frame %d: range %x != %x", j, i, d.celt.seed, v.RNG)
			}
			for k, x := range pcm {
				w := float64(v.PCM[k])
				e := float64(x) - w
				signal += w * w
				noise += e * e
			}
		}
		snr := 10 * math.Log10(signal/noise)
		if snr < 45 {
			t.Fatalf("sequence %d SNR %.2f dB", j, snr)
		}
		t.Logf("sequence %d SNR %.2f dB", j, snr)
	}
}

func TestDecoderHybridPacketAndErrors(t *testing.T) {
	seq := hybridVectors(t)[0]
	p, err := hex.DecodeString(seq[0].Packet)
	if err != nil {
		t.Fatal(err)
	}
	var ref, d Decoder
	var want, got [11520]int16
	samples := len(seq[0].PCM)
	// Twelve 10 ms frames exercise the maximum packet duration.
	packet := []byte{p[0] | 3, 12}
	for i := 0; i < 12; i++ {
		packet = append(packet, p[1:]...)
		if _, _, _, err := ref.Decode(want[i*samples:], p); err != nil {
			t.Fatal(err)
		}
	}
	n, rate, ch, err := d.Decode(got[:], packet)
	if err != nil || n != 5760 || rate != 48000 || ch != 1 || got != want || d != ref {
		t.Fatalf("120 ms packet: %d %d %d %v", n, rate, ch, err)
	}
	before, pcm := d, got
	stereo := slices.Clone(p)
	stereo[0] |= 4
	for _, bad := range [][]byte{stereo, decoderTestPacket(t), p[:1]} {
		if _, _, _, err := d.Decode(got[:], bad); err == nil || d != before || got != pcm {
			t.Fatalf("error not atomic: %v", err)
		}
	}
	if _, _, _, err := d.Decode(got[:0], p); err != io.ErrShortBuffer || d != before || got != pcm {
		t.Fatalf("short buffer: %v", err)
	}
	d.Reset()
	if d != (Decoder{}) {
		t.Fatal("reset did not clear Hybrid history")
	}
}

func TestDecoderHybridRedundancy(t *testing.T) {
	// First Hybrid packet after a CELT-to-Hybrid transition in libopus 1.5.2.
	const transition = "789178c18cd4009619fd28a14eab01f907caa39422ba7fe9e96962f13261dd147b877af35ba17ff33f0a8f07ba4853192693df0c6f746e39edb694cb87f88c17feb1ac2b97497223f7fa63a666232139eb1883c831174de1ed6473d199e6414842cd877b03937b5fa8a8f0d8a5c8b9089acc36f5a7938e598d7a29396f05eb5ef8fec5f62c4420cf183c877a608f050d34e9dd20e8fb43ee4f8f8f4236eb8334c4077b67eda8a042ca62b6ad18bcdf5ac7279ecdf1e441702a2a59e17dba229af7fa785ed985499c2ca2861f5a"
	bad, err := hex.DecodeString(transition)
	if err != nil {
		t.Fatal(err)
	}
	p, err := hex.DecodeString(hybridVectors(t)[1][0].Packet)
	if err != nil {
		t.Fatal(err)
	}
	var d Decoder
	var pcm [1920]int16
	if _, _, _, err := d.Decode(pcm[:], p); err != nil {
		t.Fatal(err)
	}
	before, previous := d, pcm
	size := len(p) - 1
	packet := []byte{p[0] | 2, byte(size)}
	if size >= 252 {
		packet = []byte{p[0] | 2, byte(252 + size%4), byte((size - 252) / 4)}
	}
	packet = append(packet, p[1:]...)
	packet = append(packet, bad[1:]...)
	if _, _, _, err := d.Decode(pcm[:], packet); err == nil || !strings.Contains(err.Error(), "transition redundancy") || d != before || pcm != previous {
		t.Fatalf("redundant second frame: %v", err)
	}
}

func TestSILKResampler48(t *testing.T) {
	// A block boundary must not change the upsampling phases or delay.
	var src [320]int16
	for i := range src {
		src[i] = int16(i * 12345)
	}
	var all, split, left [960]int16
	var a, b, c silkResampler48
	a.process(all[:], src[:], 1)
	b.process(split[:480], src[:160], 1)
	b.process(split[480:], src[160:], 1)
	if all != split || a != b {
		t.Fatal("resampler changed at frame boundary")
	}
	var stereo [640]int16
	var output [1920]int16
	for i, v := range src {
		stereo[2*i+1] = v
	}
	c.process(output[1:], stereo[1:], 2)
	for i := range left {
		left[i] = output[2*i+1]
	}
	if left != all || c != a {
		t.Fatal("resampler stride changed output")
	}
	for i := 0; i < 21; i++ {
		if all[i] != 0 {
			t.Fatal("missing input delay")
		}
	}
}
