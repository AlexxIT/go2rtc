// Package flac implements verbatim 16-bit mono and stereo FLAC encoding.
package flac

import (
	"encoding/binary"
	"sync"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/pion/rtp"
	"github.com/sigurn/crc16"
	"github.com/sigurn/crc8"
)

func Header(magic bool, sampleRate uint32, channels uint16) []byte {
	b := make([]byte, 42)

	if magic {
		copy(b, "fLaC") // [0..3]
	}

	// https://xiph.org/flac/format.html#metadata_block_header
	b[4] = 0x80 // [4] lastMetadata=1 (1 bit), blockType=0 - STREAMINFO (7 bit)
	b[7] = 0x22 // [5..7] blockLength=34 (24 bit)

	// Important for Apple QuickTime player:
	// 1. Both values should be same
	// 2. Maximum value = 32768
	binary.BigEndian.PutUint16(b[8:], 32768)  // [8..9] info.BlockSizeMin=16 (16 bit)
	binary.BigEndian.PutUint16(b[10:], 32768) // [10..11] info.BlockSizeMin=65535 (16 bit)

	// [12..14] info.FrameSizeMin=0 (24 bit)
	// [15..17] info.FrameSizeMax=0 (24 bit)

	b[18] = byte(sampleRate >> 12)
	b[19] = byte(sampleRate >> 4)
	b[20] = byte(sampleRate<<4) | byte(max(channels, 1)-1)<<1 // sample rate (20 bit), channels-1 (3 bit)

	b[21] = 0xF0 // [21..25] info.BitsPerSample=16-1 (5 bit), info.NSamples (36 bit)

	// [26..41] MD5sum (16 bytes)

	return b
}

var table8 *crc8.Table
var table16 *crc16.Table
var once sync.Once

// SupportsRate reports whether the encoder supports the sample rate.
func SupportsRate(clockRate uint32) bool {
	return rateCode(clockRate) != 0
}

// Share the supported sample rates between negotiation and frame encoding.
func rateCode(clockRate uint32) byte {
	switch clockRate {
	case 8000:
		return 0b0100
	case 16000:
		return 0b0101
	case 22050:
		return 0b0110
	case 24000:
		return 0b0111
	case 32000:
		return 0b1000
	case 44100:
		return 0b1001
	case 48000:
		return 0b1010
	case 96000:
		return 0b1011
	default:
		return 0
	}
}

// NewEncoder encodes interleaved PCM or G.711 bytes into a FLAC frame.
func NewEncoder(codecName string, clockRate uint32, channels uint8) func([]byte) []byte {
	// The input must be interleaved mono or stereo linear PCM or G.711.
	width := pcm.BytesPerSample(&core.Codec{Name: codecName})
	if width == 0 || channels > 2 {
		return nil
	}

	channels = max(channels, 1)
	frameSize := width * int(channels)

	sr := rateCode(clockRate)
	if sr == 0 {
		return nil
	}

	once.Do(func() {
		table8 = crc8.MakeTable(crc8.CRC8)
		table16 = crc16.MakeTable(crc16.CRC16_BUYPASS)
	})

	var sampleNumber uint64

	return func(src []byte) []byte {
		if len(src)%frameSize != 0 {
			return nil // Incomplete audio frame.
		}
		samples := len(src) / frameSize

		// TODO: Add support for samples > 32768
		if samples == 0 || samples > 32768 {
			return nil // Outside the block size advertised by Header.
		}

		// https://xiph.org/flac/format.html#frame_header
		buf := make([]byte, samples*int(channels)*2+30)

		// 1. Frame header
		buf[0] = 0xFF
		buf[1] = 0xF9                   // [0..1] syncCode=0xFFF8 - reserved (15 bit), blockStrategy=1 - variable-blocksize (1 bit)
		buf[2] = 0x70 | sr              // blockSizeType=7 (4 bit), sampleRate=4 - 8000 (4 bit)
		buf[3] = (channels-1)<<4 | 0x08 // independent channels, 16-bit samples

		n := 4 + writeNumber(buf[4:], sampleNumber)
		sampleNumber += uint64(samples)

		// this is wrong but very simple frame block size value
		binary.BigEndian.PutUint16(buf[n:], uint16(samples-1))
		n += 2

		buf[n] = crc8.Checksum(buf[:n], table8)
		n += 1

		// FLAC stores one verbatim subframe per channel, not interleaved PCM.
		for ch := 0; ch < int(channels); ch++ {
			buf[n] = 0x02 // verbatim subframe, no wasted bits
			n++

			switch codecName {
			case core.CodecPCMA:
				for i := ch; i < len(src); i += frameSize {
					binary.BigEndian.PutUint16(buf[n:], uint16(pcm.PCMAtoPCM(src[i])))
					n += 2
				}
			case core.CodecPCMU:
				for i := ch; i < len(src); i += frameSize {
					binary.BigEndian.PutUint16(buf[n:], uint16(pcm.PCMUtoPCM(src[i])))
					n += 2
				}
			case core.CodecPCM:
				if channels == 1 {
					n += copy(buf[n:], src)
					break
				}
				for i := ch * 2; i < len(src); i += frameSize {
					buf[n], buf[n+1] = src[i], src[i+1]
					n += 2
				}
			case core.CodecPCML:
				for i := ch * 2; i < len(src); i += frameSize {
					buf[n], buf[n+1] = src[i+1], src[i]
					n += 2
				}
			}
		}

		// Frame footer
		crc := crc16.Checksum(buf[:n], table16)
		binary.BigEndian.PutUint16(buf[n:], crc)
		n += 2

		return buf[:n]
	}
}

// Encoder adapts the byte encoder to an RTP handler.
func Encoder(codecName string, clockRate uint32, channels uint8, handler core.HandlerFunc) core.HandlerFunc {
	encode := NewEncoder(codecName, clockRate, channels)
	if encode == nil {
		return nil
	}
	return func(packet *rtp.Packet) {
		payload := encode(packet.Payload)
		if len(payload) == 0 {
			return
		}
		clone := *packet
		clone.Payload = payload
		handler(&clone)
	}
}

// writeNumber encodes a sample number using the FLAC extended UTF-8
// integer representation (RFC 9639). No Unicode validity restrictions apply.
func writeNumber(dst []byte, v uint64) int {
	v &= (1 << 36) - 1
	if v < 1<<7 {
		dst[0] = byte(v)
		return 1
	}
	n := 2
	for n < 7 && v >= 1<<uint(5*n+1) {
		n++
	}
	for i := n - 1; i > 0; i-- {
		dst[i] = 0x80 | byte(v&0x3f)
		v >>= 6
	}
	dst[0] = byte(0xff<<uint(8-n)) | byte(v)
	return n
}

// FrameSamples reads the explicit block size in the variable-blocksize
// frames produced by Encoder. It returns zero for other frame headers.
func FrameSamples(b []byte) uint32 {
	if len(b) < 7 || b[0] != 0xFF || b[1] != 0xF9 || b[2]>>4 != 7 {
		return 0
	}
	first := b[4]
	n := 1
	if first&0x80 != 0 {
		n = 0
		for mask := byte(0x80); first&mask != 0 && n < 8; mask >>= 1 {
			n++
		}
		if n < 2 || n > 7 {
			return 0
		}
	}
	i := 4 + n
	if i+2 > len(b) {
		return 0
	}
	return uint32(binary.BigEndian.Uint16(b[i:])) + 1
}
