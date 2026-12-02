package nut

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
	"github.com/AlexxIT/go2rtc/pkg/h265"
)

// streamCodec maps a NUT stream to a core.Codec. The second result
// is the original NAL length field size for H.264/H.265 (zero for Annex B).
// A nil codec means the stream is not exposed to consumers.
func streamCodec(s Stream) (*core.Codec, uint8) {
	switch s.Class {
	case classVideo:
		return videoStreamCodec(s)
	case classAudio:
		return audioStreamCodec(s), 0
	default:
		return nil, 0
	}
}

// videoStreamCodec recognizes supported compressed video tags and planar
// raw formats, returning metadata suitable for downstream consumers.
func videoStreamCodec(s Stream) (*core.Codec, uint8) {
	switch s.Tag {
	case "H264", "h264", "avc1", "AVC1":
		return videoCodec(s, false)
	case "HEVC", "hevc", "hvc1", "hev1":
		return videoCodec(s, true)
	case "MJPG", "JPEG":
		return &core.Codec{
			Name:        core.CodecJPEG,
			ClockRate:   90000,
			PayloadType: core.PayloadTypeRAW,
		}, 0
	}

	// Reuse the y4m colorspace names in RAW codec metadata.
	var colorspace string
	switch s.Tag {
	case "I420":
		colorspace = "420jpeg"
	case "Y42B":
		colorspace = "422"
	case "444P":
		colorspace = "444"
	case "Y800":
		colorspace = "mono"
	default:
		return nil, 0
	}

	if rawSize(s) == 0 {
		return nil, 0
	}

	return &core.Codec{
		Name:        core.CodecRAW,
		ClockRate:   90000,
		PayloadType: core.PayloadTypeRAW,
		FmtpLine:    fmt.Sprintf("width=%d;height=%d;colorspace=%s", s.Width, s.Height, colorspace),
	}, 0
}

// audioStreamCodec maps supported NUT audio tags to internal codecs and
// validates codec-specific configuration where it is required. Container
// sample rates and RTP clock rates are not always identical.
func audioStreamCodec(s Stream) *core.Codec {
	if s.Channels > 2 {
		return nil
	}

	// These audio payloads are already compatible with RTP. The RTSP consumer
	// only converts little-endian PCM for RTP tracks.
	codec := &core.Codec{
		ClockRate:   s.SampleRate,
		Channels:    s.Channels,
		PayloadType: 96,
	}

	switch s.Tag {
	case "ALAW", "\x06\x00", "\x06\x00\x00\x00":
		codec.Name = core.CodecPCMA
	case "ULAW", "\x07\x00", "\x07\x00\x00\x00":
		codec.Name = core.CodecPCMU
	case "PSD\x10":
		codec.Name = core.CodecPCML
	case "\x10DSP":
		codec.Name = core.CodecPCM
	case "\x8f\x02", "\x8f\x02\x00\x00":
		// G.722 uses 16 kHz audio samples but an 8 kHz RTP clock.
		// Only the standard mono configuration is handled here.
		if s.SampleRate != 16000 || s.Channels != 1 {
			return nil
		}
		codec.Name = core.CodecG722
		codec.ClockRate = 8000

	case "Opus":
		if len(s.Extra) < 19 || !bytes.HasPrefix(s.Extra, []byte("OpusHead")) {
			return nil
		}
		// OpusHead: byte 9 is the channel count, byte 18 is the
		// mapping family. Family zero covers ordinary mono and stereo.
		if s.Extra[9] != s.Channels || s.Extra[18] != 0 {
			return nil
		}

		// TODO: use original OPUS ClockRate and Channels
		codec.Name = core.CodecOpus
		codec.ClockRate = 48000
		codec.Channels = 2

	case "\xff\x00", "\xff\x00\x00\x00", "AAC ", "mp4a":
		if !validAACConfig(s) {
			return nil
		}

		codec.Name = core.CodecAAC
		codec.PayloadType = core.PayloadTypeRAW
		// Advertise the AudioSpecificConfig to consumers; AAC packets
		// themselves remain raw access units.
		codec.FmtpLine = aac.FMTP + hex.EncodeToString(s.Extra)

	default:
		return nil
	}

	return codec
}

// validAACConfig checks the initial AudioSpecificConfig fields against
// the stream header. Only AAC-LC with standard sampling rates and matching
// channel configuration is accepted by this reader.
func validAACConfig(s Stream) bool {
	// Audio object type occupies the first five bits; 2 means AAC-LC.
	if len(s.Extra) < 2 || s.Extra[0]>>3 != 2 {
		return false
	}

	rates := [...]uint32{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}
	// The four-bit sampling frequency index spans the first two bytes.
	// Index 15 (explicit frequency) is not supported.
	idx := (s.Extra[0]&7)<<1 | s.Extra[1]>>7

	return idx < uint8(len(rates)) && rates[idx] == s.SampleRate && (s.Extra[1]>>3)&15 == s.Channels
}

// rawSize calculates the exact payload size of a supported planar 8-bit
// frame matching the y4m representation. It returns zero for
// unsupported formats, invalid subsampling dimensions or oversized frames.
func rawSize(s Stream) int {
	// uint16 dimensions cannot overflow their uint32 product. Bound the
	// pixel count before applying the bytes-per-pixel multiplier.
	pixels := uint32(s.Width) * uint32(s.Height)
	if pixels > maxFrame {
		return 0
	}

	var size uint32
	switch s.Tag {
	case "I420":
		// 4:2:0: chroma planes are half width and half height.
		if s.Width%2 != 0 || s.Height%2 != 0 {
			return 0
		}
		size = pixels * 3 / 2
	case "Y42B":
		// 4:2:2: chroma planes are half width, full height.
		if s.Width%2 != 0 {
			return 0
		}
		size = pixels * 2
	case "444P":
		size = pixels * 3
	case "Y800":
		size = pixels
	}

	if size > maxFrame {
		return 0
	}
	return int(size)
}

// videoCodec extracts H.264/H.265 configuration for codec negotiation and
// returns the original NAL length field size needed to decode later frames.
// Parameter sets are converted to the internal four-byte AVCC representation.
func videoCodec(s Stream, hevc bool) (*core.Codec, uint8) {
	// For sample-entry-style tags, require configuration data to determine
	// the framing. Annex B streams can carry parameter sets in-band.
	if len(s.Extra) == 0 && (s.Tag == "avc1" || s.Tag == "AVC1" || s.Tag == "hvc1" || s.Tag == "hev1") {
		return nil, 0
	}

	var ps []byte
	var lengthSize uint8

	if len(s.Extra) > 0 && s.Extra[0] == 1 {
		// AVCDecoderConfigurationRecord (avcC) or
		// HEVCDecoderConfigurationRecord (hvcC), configurationVersion = 1.
		var ok bool
		ps, lengthSize, ok = configNALUs(s.Extra, hevc)
		if !ok {
			return nil, 0
		}
	} else if len(s.Extra) > 0 {
		// Annex B parameter sets with 3- or 4-byte start codes.
		if !isAnnexB(s.Extra) {
			return nil, 0
		}
		ps = annexb.EncodeToAVCC(s.Extra)
	}

	if hevc {
		return h265.AVCCToCodec(ps), lengthSize
	}
	return h264.AVCCToCodec(ps), lengthSize
}

// configNALUs converts AVCDecoderConfigurationRecord / HEVCDecoderConfigurationRecord
// to the length-prefixed parameter sets expected by the existing codec helpers.
// It also returns the NAL length field size used by the original video samples.
func configNALUs(b []byte, hevc bool) ([]byte, uint8, bool) {
	var out []byte
	var n uint8

	// Both avcC and hvcC store NAL units with a 16-bit length prefix.
	// Convert them to the internal AVCC format with 32-bit lengths.
	read := func(count int) bool {
		for range count {
			if len(b) < 2 {
				return false
			}

			size := int(binary.BigEndian.Uint16(b))
			b = b[2:]
			if size == 0 || size > len(b) {
				return false
			}

			out = binary.BigEndian.AppendUint32(out, uint32(size))
			out = append(out, b[:size]...)
			b = b[size:]
		}
		return true
	}

	if hevc {
		// HEVCDecoderConfigurationRecord (hvcC).
		// Fixed header: 23 bytes.
		if len(b) < 23 {
			return nil, 0, false
		}

		// Byte 21: lengthSizeMinusOne (lowest 2 bits).
		// Defines the NAL unit length field size in video samples.
		n = (b[21] & 3) + 1

		// Byte 22: numOfArrays.
		// Each array contains NAL units of the same type (VPS, SPS, PPS, etc.).
		arrays := b[22]
		b = b[23:]

		for range arrays {
			// Array header:
			// 1 byte: array_completeness, reserved, NAL_unit_type
			// 2 bytes: numNalus
			if len(b) < 3 {
				return nil, 0, false
			}

			count := int(binary.BigEndian.Uint16(b[1:3]))
			b = b[3:]

			if !read(count) {
				return nil, 0, false
			}
		}
	} else {
		// AVCDecoderConfigurationRecord (avcC).
		// Fixed header: 6 bytes before the SPS list.
		if len(b) < 6 {
			return nil, 0, false
		}

		// Byte 4: lengthSizeMinusOne (lowest 2 bits).
		n = (b[4] & 3) + 1

		// Byte 5: numOfSequenceParameterSets (lowest 5 bits).
		count := int(b[5] & 31)
		b = b[6:]

		// Read SPS NAL units and ensure the PPS count is present.
		if !read(count) || len(b) == 0 {
			return nil, 0, false
		}

		// numOfPictureParameterSets follows the SPS list.
		count = int(b[0])
		b = b[1:]

		// Read PPS NAL units.
		if !read(count) {
			return nil, 0, false
		}
	}

	// Only 1-, 2- and 4-byte NAL unit lengths are supported.
	if n == 3 {
		return nil, 0, false
	}

	// Parameter sets always use 4-byte lengths internally.
	// n describes the original length field size in video samples.
	return out, n, true
}

// isAnnexB checks for an Annex B start code at the beginning of a buffer.
// It identifies the framing, rather than validating every NAL unit.
func isAnnexB(b []byte) bool {
	return bytes.HasPrefix(b, []byte{0, 0, 1}) || bytes.HasPrefix(b, []byte{0, 0, 0, 1})
}

// videoPayload converts a NUT H.264/H.265 frame to the four-byte
// length-prefixed internal representation. n describes
// the original framing (zero for Annex B); nil signals invalid data.
func videoPayload(b []byte, n uint8, hevc bool) []byte {
	// Minimum NAL unit header size: 1 byte for H.264, 2 bytes for H.265.
	header := 1
	if hevc {
		header = 2
	}

	// Convert the original bitstream format to 4-byte length-prefixed NAL units.
	switch n {
	case 0:
		// Annex B: NAL units separated by 3- or 4-byte start codes.
		if !isAnnexB(b) {
			return nil
		}
		b = annexb.EncodeToAVCC(b)

	case 1, 2:
		// Length-prefixed format with 1- or 2-byte NAL unit lengths.
		// Expand each length field to 4 bytes.
		var out []byte
		for len(b) > 0 {
			// Ensure the complete length field is available.
			if len(b) < int(n) {
				return nil
			}

			// Read the NAL unit length in big-endian byte order.
			size := int(b[0])
			if n == 2 {
				size = int(binary.BigEndian.Uint16(b))
			}
			b = b[n:]

			// Reject truncated NAL units or incomplete NAL headers.
			if size < header || size > len(b) {
				return nil
			}

			// Write a 4-byte length followed by the unchanged NAL unit.
			out = binary.BigEndian.AppendUint32(out, uint32(size))
			out = append(out, b[:size]...)
			b = b[size:]
		}
		b = out

	case 4:
		// Already in the internal AVCC format. No conversion needed.

	default:
		// Unsupported NAL unit length field size.
		return nil
	}

	// Validate and normalize the resulting 4-byte length-prefixed bitstream.
	return annexb.NormalizeAVCC(b, header)
}
