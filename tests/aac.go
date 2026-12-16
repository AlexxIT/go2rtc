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

// Encode synthetic camera-like audio and decode it with both implementations.
// This also checks the raw access units in a real ADTS container.
func aacEncoderReference(t *scenario, root string) {
	for _, rate := range []int{7350, 8000, 11025, 12000, 16000, 22050, 24000, 32000, 44100, 48000, 64000, 88200, 96000} {
		for channels := 1; channels <= 2; channels++ {
			name := fmt.Sprintf("aac-native-%d-%d", rate, channels)
			bitrate := min(rate*2, 64000) * channels
			e, err := aac.NewEncoder(uint32(rate), channels, bitrate)
			must(t, err)
			d, err := aac.NewDecoder(e.Config())
			must(t, err)
			src := make([]int16, e.FrameSize()*channels)
			header := aac.CodecToADTS(aac.ConfigToCodec(e.Config()))
			var data []byte
			var pcm []int16
			var au []byte
			frames := 12
			for frame := 0; frame < frames; frame++ {
				for i := 0; i < e.FrameSize(); i++ {
					for ch := 0; ch < channels; ch++ {
						x := float64(frame*e.FrameSize()+i) / float64(rate)
						v := 7000*math.Sin(2*math.Pi*440*x) + 3000*math.Sin(2*math.Pi*float64(740+110*ch)*x)
						if frame == 0 || frame == 4 || frame == frames-1 {
							v = 0
						}
						if frame == 5 && i == 512 {
							v = 26000
						}
						src[i*channels+ch] = int16(v)
					}
				}
				au, err = e.Encode(au[:0], src)
				must(t, err)
				var h [7]byte
				copy(h[:], header)
				aac.WriteADTSSize(h[:], uint16(len(au)+len(h)))
				data = append(data, h[:]...)
				data = append(data, au...)
				pcm, err = d.Decode(pcm, au)
				must(t, err)
			}
			require(t, len(pcm) == frames*len(src), "%s: PCM length mismatch", name)
			require(t, int64(len(data)-7*frames)*8*int64(rate) <= int64(bitrate)*int64(frames)*int64(e.FrameSize()), "%s: bitrate exceeded", name)
			path := name + ".aac"
			must(t, os.WriteFile(filepath.Join(root, path), data, 0600))
			ref := ffmpeg(t, root, name+"-decode", "-f", "aac", "-i", path, "-f", "s16le", "-")
			require(t, len(ref) == len(pcm)*2, "%s: reference PCM length mismatch", name)
			var energy, noise float64
			for i, v := range pcm {
				want := float64(int16(binary.LittleEndian.Uint16(ref[i*2:])))
				delta := float64(v) - want
				energy += want * want
				noise += delta * delta
			}
			snr := 10 * math.Log10(energy/noise)
			require(t, energy > 0 && snr >= 80, "%s: decoder SNR %.2f dB", name, snr)
		}
	}
}
