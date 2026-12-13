// Package pcm - support raw (verbatim) PCM 16 bit in the FLAC container:
// - only 1 channel
// - only 16 bit per sample
// - only 8000, 16000, 24000, 48000 sample rate
package pcm

import (
	"encoding/binary"
	"sync"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
	"github.com/sigurn/crc16"
	"github.com/sigurn/crc8"
)

func FLACHeader(magic bool, sampleRate uint32) []byte {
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
	b[20] = byte(sampleRate << 4) // [18..20] info.SampleRate=8000 (20 bit), info.NChannels=1-1 (3 bit)

	b[21] = 0xF0 // [21..25] info.BitsPerSample=16-1 (5 bit), info.NSamples (36 bit)

	// [26..41] MD5sum (16 bytes)

	return b
}

var table8 *crc8.Table
var table16 *crc16.Table
var once sync.Once

// FLACCodec describes the output of the verbatim encoder without creating it.
// Keep the existing stereo workaround: interleaved samples are written as
// mono at twice the input rate. True stereo requires a different encoder.
func FLACCodec(src *core.Codec) *core.Codec {
	if src == nil {
		return nil
	}

	if src.Name == core.CodecG722 {
		if !CanTranscode(src, src) {
			return nil
		}
		return &core.Codec{Name: core.CodecFLAC, ClockRate: 16000, Channels: 1, PayloadType: core.PayloadTypeRAW}
	}

	if BytesPerSample(src) == 0 || src.Channels > 2 || src.ClockRate > 96000 {
		return nil
	}

	rate := src.ClockRate
	if src.Channels == 2 {
		rate *= 2
	}
	if flacRateCode(rate) == 0 {
		return nil
	}

	return &core.Codec{Name: core.CodecFLAC, ClockRate: rate, Channels: 1, PayloadType: core.PayloadTypeRAW}
}

// Share the supported sample rates between negotiation and frame encoding.
func flacRateCode(clockRate uint32) byte {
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

func FLACEncoder(codecName string, clockRate uint32, handler core.HandlerFunc) core.HandlerFunc {
	sr := flacRateCode(clockRate)
	if sr == 0 {
		return nil
	}

	if codecName == core.CodecG722 {
		// Decode G.722 and convert RTP timestamps to the PCM sample clock.
		src := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
		dst := &core.Codec{Name: core.CodecPCM, ClockRate: clockRate}

		return TranscodeHandler(dst, src, FLACEncoder(dst.Name, dst.ClockRate, handler))
	}

	once.Do(func() {
		table8 = crc8.MakeTable(crc8.CRC8)
		table16 = crc16.MakeTable(crc16.CRC16_BUYPASS)
	})

	var sampleNumber uint64

	return func(packet *rtp.Packet) {
		samples := len(packet.Payload)

		if codecName == core.CodecPCM || codecName == core.CodecPCML {
			if samples%2 != 0 {
				return // Incomplete PCM sample.
			}
			samples /= 2
		}

		// TODO: Add support for samples > 32768
		if samples == 0 || samples > 32768 {
			return // Outside the block size advertised by FLACHeader.
		}

		// https://xiph.org/flac/format.html#frame_header
		buf := make([]byte, samples*2+30)

		// 1. Frame header
		buf[0] = 0xFF
		buf[1] = 0xF9      // [0..1] syncCode=0xFFF8 - reserved (15 bit), blockStrategy=1 - variable-blocksize (1 bit)
		buf[2] = 0x70 | sr // blockSizeType=7 (4 bit), sampleRate=4 - 8000 (4 bit)
		buf[3] = 0x08      // channels=1-1 (4 bit), sampleSize=4 - 16 (3 bit), reserved=0 (1 bit)

		n := 4 + writeFLACNumber(buf[4:], sampleNumber)
		sampleNumber += uint64(samples)

		// this is wrong but very simple frame block size value
		binary.BigEndian.PutUint16(buf[n:], uint16(samples-1))
		n += 2

		buf[n] = crc8.Checksum(buf[:n], table8)
		n += 1

		// 2. Subframe header
		buf[n] = 0x02 // padding=0 (1 bit), subframeType=1 - verbatim (6 bit), wastedFlag=0 (1 bit)
		n += 1

		// 3. Subframe
		switch codecName {
		case core.CodecPCMA:
			for _, b := range packet.Payload {
				s16 := PCMAtoPCM(b)
				buf[n] = byte(s16 >> 8)
				buf[n+1] = byte(s16)
				n += 2
			}
		case core.CodecPCMU:
			for _, b := range packet.Payload {
				s16 := PCMUtoPCM(b)
				buf[n] = byte(s16 >> 8)
				buf[n+1] = byte(s16)
				n += 2
			}
		case core.CodecPCM:
			n += copy(buf[n:], packet.Payload)
		case core.CodecPCML:
			// reverse endian from little to big
			size := len(packet.Payload)
			for i := 0; i < size; i += 2 {
				buf[n] = packet.Payload[i+1]
				buf[n+1] = packet.Payload[i]
				n += 2
			}
		}

		// 4. Frame footer
		crc := crc16.Checksum(buf[:n], table16)
		binary.BigEndian.PutUint16(buf[n:], crc)
		n += 2

		clone := *packet
		clone.Payload = buf[:n]

		handler(&clone)
	}
}

// writeFLACNumber encodes a sample number using the FLAC extended UTF-8
// integer representation (RFC 9639). No Unicode validity restrictions apply.
func writeFLACNumber(dst []byte, v uint64) int {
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

// FLACFrameSamples reads the explicit block size in the variable-blocksize
// frames produced by FLACEncoder. It returns zero for other frame headers.
func FLACFrameSamples(b []byte) uint32 {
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
