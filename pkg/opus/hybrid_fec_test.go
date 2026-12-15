package opus

import (
	"io"
	"testing"
	"time"
)

func TestHybridFECFormats(t *testing.T) {
	vectors := readFECVectors(t, "hybrid_fec")
	// 10 ms SWB and 20 ms FB packets, with complete mono LBRR.
	for _, v := range []silkFECVector{vectors[0], vectors[len(vectors)-1]} {
		duration := time.Duration(v.Ms) * time.Millisecond
		packet := fecPacket(t, v.Next)
		for _, rate := range []int{8000, 12000, 16000, 24000, 48000} {
			for _, ch := range []int{1, 2} {
				d, _ := NewDecoder(rate, ch)
				var pcm [11520]int16
				for _, p := range v.Packets {
					if _, err := d.Decode(pcm[:], fecPacket(t, p)); err != nil {
						t.Fatal(err)
					}
				}
				before, output := *d, pcm
				n := rate * v.Ms / 1000 * ch
				if got, err := d.DecodeFEC(pcm[:n-1], packet, duration); got != 0 || err != io.ErrShortBuffer || *d != before || pcm != output {
					t.Fatal("short buffer changed state")
				}

				// These changes are rejected before consuming entropy symbols.
				for _, toc := range []byte{packet[0] ^ 16, packet[0] | 4, packet[0] ^ 8} {
					p := append([]byte(nil), packet...)
					p[0] = toc
					if got, err := d.DecodeFEC(pcm[:], p, duration); got != 0 || err != nil || *d != before || pcm != output {
						t.Fatal("bandwidth, channel or duration mismatch changed state")
					}
				}
				if got, err := d.DecodeFEC(pcm[:], packet, duration); got != n || err != nil || d.decoder.finalRange != v.Rng {
					t.Fatalf("%d/%d/%d: %d %v", rate, ch, v.Ms, got, err)
				}
				if d.decoder.celt.seed == before.decoder.celt.seed || d.decoder.celt.mdct == before.decoder.celt.mdct {
					t.Fatal("high-band synthesis history did not advance")
				}
				if d.decoder.celt.lossDuration != v.Ms*2/5 {
					t.Fatal("missing CELT loss duration")
				}
				if ch == 2 {
					for i := 0; i < n; i += 2 {
						if pcm[i] != pcm[i+1] {
							t.Fatal("mono FEC channel duplication")
						}
					}
				}
				if got, err := d.Decode(pcm[:], packet); got != n || err != nil || d.decoder.finalRange != v.NextRng {
					t.Fatalf("next packet: %d %v", got, err)
				}
				if d.decoder.celt.lossDuration != 0 {
					t.Fatal("CELT loss duration was not cleared")
				}
				d.Reset()
				if got, err := d.DecodeFEC(pcm[:], packet, duration); got != 0 || err != nil {
					t.Fatal("FEC without decoder history")
				}
			}
		}
	}
}
