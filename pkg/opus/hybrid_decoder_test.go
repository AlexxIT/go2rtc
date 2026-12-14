package opus

import (
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"os"
	"slices"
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
	// Construct a valid SILK layer followed by an impossible redundancy size.
	var bad [60]byte
	e := newRangeEncoder(bad[:])
	if err := encodeSILKFrame(&e, [4]int{32, 4, 4, 4}, silkLSFIndices{interp: 4}, 0, 0, &[320]int16{}); err != nil {
		t.Fatal(err)
	}
	e.encodeBit(true, 12)
	e.encodeBit(true, 1)
	e.encodeUint(255, 256)
	if err := e.finish(); err != nil {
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
	packet = append(packet, bad[:]...)
	if _, _, _, err := d.Decode(pcm[:], packet); err == nil || err.Error() != "opus: invalid transition redundancy" || d != before || pcm != previous {
		t.Fatalf("invalid redundancy in second frame: %v", err)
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
