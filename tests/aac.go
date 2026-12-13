package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/AlexxIT/go2rtc/pkg/aac"
)

// Compare native AAC-LC decoding against FFmpeg across all standard rates.
// PNS is disabled here because independent decoders need not generate identical noise.
func aacDecoderReference(t *scenario, root string) {
	for _, rate := range []int{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350} {
		for channels := 1; channels <= 2; channels++ {
			name := fmt.Sprintf("aac-%d-%d", rate, channels)
			signal := fmt.Sprintf("aevalsrc=0.25*sin(2*PI*440*t)*lt(mod(t\\,0.07)\\,0.025)|0.22*sin(2*PI*720*t)*lt(mod(t\\,0.09)\\,0.025):s=%d:d=0.3", rate)
			data := ffmpeg(t, root, name+"-encode", "-f", "lavfi", "-i", signal, "-ac", fmt.Sprint(channels), "-c:a", "aac", "-b:a", "64k", "-aac_pns", "0", "-aac_is", "1", "-aac_tns", "1", "-f", "adts", "-")
			// Store the input for the independent reference decoder and diagnostics.
			path := name + ".aac"
			must(t, os.WriteFile(filepath.Join(root, path), data, 0600))
			ref := ffmpeg(t, root, name+"-decode", "-f", "aac", "-i", path, "-f", "s16le", "-")
			d, err := aac.NewDecoder(aac.EncodeConfig(aac.TypeAACLC, uint32(rate), byte(channels), false))
			must(t, err)
			var pcm []int16
			for len(data) > 0 {
				require(t, aac.IsADTS(data), "%s: invalid ADTS", name)
				n := int(aac.ReadADTSSize(data))
				h := aac.ADTSHeaderLen(data)
				require(t, n >= h && n <= len(data), "%s: invalid ADTS frame size", name)
				pcm, err = d.Decode(pcm, data[h:n])
				must(t, err)
				data = data[n:]
			}
			require(t, len(pcm)*2 == len(ref), "%s: PCM length mismatch", name)
			var energy, noise float64
			for i, v := range pcm {
				want := float64(int16(binary.LittleEndian.Uint16(ref[i*2:])))
				delta := float64(v) - want
				energy += want * want
				noise += delta * delta
			}
			snr := 10 * math.Log10(energy/noise)
			require(t, energy > 0 && snr >= 80, "%s: SNR %.2f dB", name, snr)
		}
	}
}
