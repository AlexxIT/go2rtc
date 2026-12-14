package nut

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"image/jpeg"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
	"github.com/AlexxIT/go2rtc/pkg/h265"
)

// codecStream translates core.Codec into NUT stream metadata. Keep it
// symmetric with streamCodec where possible. Video dimensions may be filled
// later, from the first keyframe, when the source has no SDP parameter sets.
func codecStream(codec *core.Codec) (Stream, error) {
	s := Stream{TimeBase: TimeBase{1, codec.ClockRate}}
	if codec.ClockRate == 0 || codec.ClockRate > 768000 {
		return s, errInvalid
	}

	if codec.IsVideo() {
		s.Class = classVideo

		switch codec.Name {
		case core.CodecH264:
			s.Tag = "H264"

			sps, pps := h264.GetParameterSet(codec.FmtpLine)
			s.Extra = annexb.DecodeAVCC(h264.JoinNALU(sps, pps), false)
			setVideoSize(&s, codec.Name, sps)

		case core.CodecH265:
			s.Tag = "HEVC"

			vps, sps, pps := h265.GetParameterSet(codec.FmtpLine)
			s.Extra = annexb.DecodeAVCC(h264.JoinNALU(vps, sps, pps), false)
			setVideoSize(&s, codec.Name, sps)

		case core.CodecJPEG:
			s.Tag = "MJPG"

		case core.CodecRAW:
			// RAW frames already carry dimensions and chroma subsampling in fmtp.
			w := core.Atoi(core.Between(codec.FmtpLine, "width=", ";"))
			h := core.Atoi(core.Between(codec.FmtpLine, "height=", ";"))
			if w <= 0 || w > 65535 || h <= 0 || h > 65535 {
				return s, errInvalid
			}
			s.Width, s.Height = uint16(w), uint16(h)

			switch core.Between(codec.FmtpLine, "colorspace=", ";") {
			case "420", "420jpeg", "420mpeg2", "420paldv":
				s.Tag = "I420"
			case "422":
				s.Tag = "Y42B"
			case "444":
				s.Tag = "444P"
			case "mono":
				s.Tag = "Y800"
			}

			if rawSize(s) == 0 {
				return s, errInvalid
			}

		default:
			return s, errInvalid
		}

		return s, nil
	}

	// In core.Codec, a missing channel count means mono for these audio codecs.
	// Keep the RTP clock as the time base, even for G.722 (8 kHz clock, 16 kHz audio).
	s.Class = classAudio
	s.SampleRate = codec.SampleRate()
	s.Channels = max(codec.Channels, 1)

	if s.Channels > 2 {
		return s, errInvalid
	}

	switch codec.Name {
	case core.CodecPCMA:
		s.Tag = "ALAW"
	case core.CodecPCMU:
		s.Tag = "ULAW"
	case core.CodecPCM:
		s.Tag = "\x10DSP"
	case core.CodecPCML:
		s.Tag = "PSD\x10"

	case core.CodecG722:
		if s.Channels != 1 || codec.ClockRate != 8000 {
			return s, errInvalid
		}
		s.Tag = "\x8f\x02\x00\x00"

	case core.CodecAAC, core.CodecELD:
		s.Tag = "\xff\x00\x00\x00"

		// FFmpeg needs the AudioSpecificConfig, not an ADTS header.
		var err error
		s.Extra, err = hex.DecodeString(core.Between(codec.FmtpLine, "config=", ";"))
		if err != nil {
			return s, errInvalid
		}

		if codec.Name == core.CodecELD {
			// HomeKit advertises a fixed ELD config for FFmpeg. Preserve
			// the RTP clock in TimeBase, but use the ASC sample rate.
			objType, _, _, rate := aac.DecodeConfig(s.Extra)
			if objType != aac.TypeAACELD {
				return s, errInvalid
			}
			s.SampleRate = rate
		}

		if !validAACConfig(s) {
			return s, errInvalid
		}

	case core.CodecOpus:
		if codec.ClockRate != 48000 {
			return s, errInvalid
		}
		s.Tag = "Opus"

		// RTP Opus is advertised as stereo even for mono packets.
		// Use mapping family 0 with no pre-skip: these are live RTP packets,
		// not the start of an Ogg recording with encoder delay.
		s.Channels = 2
		s.Extra = make([]byte, 19)
		copy(s.Extra, "OpusHead")
		s.Extra[8], s.Extra[9] = 1, s.Channels
		binary.LittleEndian.PutUint32(s.Extra[12:], s.SampleRate)

	default:
		return s, errInvalid
	}

	return s, nil
}

// videoDimensions prefers the in-band SPS over the SDP dimensions: cameras
// can advertise stale metadata. JPEG has no SDP dimensions, and RAW was
// already validated by codecStream. Called only before the headers are sent.
func videoDimensions(s *Stream, codec *core.Codec, data []byte) bool {
	switch codec.Name {
	case core.CodecH264, core.CodecH265:
		updateVideoConfig(s, codec, data)

	case core.CodecJPEG:
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil ||
			cfg.Width <= 0 || cfg.Width > 65535 ||
			cfg.Height <= 0 || cfg.Height > 65535 {
			return false
		}
		s.Width, s.Height = uint16(cfg.Width), uint16(cfg.Height)
	}

	return s.Width != 0 && s.Height != 0
}

// updateVideoConfig uses parameter sets from the first keyframe in preference
// to the SDP. Keep SDP sets as a fallback if the frame contains only some of
// them. Update the dimensions and extradata together, only with a valid SPS.
func updateVideoConfig(s *Stream, codec *core.Codec, data []byte) {
	var vps, sps, pps []byte
	if codec.Name == core.CodecH264 {
		sps, pps = h264.GetParameterSet(codec.FmtpLine)
	} else {
		vps, sps, pps = h265.GetParameterSet(codec.FmtpLine)
	}

	for len(data) > 0 {
		n := annexb.AVCCNALUSize(data)
		if n <= 4 {
			break
		}

		nalu := data[4:n]
		if codec.Name == core.CodecH264 {
			switch h264.NALUType(data) {
			case h264.NALUTypeSPS:
				sps = nalu
			case h264.NALUTypePPS:
				pps = nalu
			}
		} else {
			switch h265.NALUType(data) {
			case h265.NALUTypeVPS:
				vps = nalu
			case h265.NALUTypeSPS:
				sps = nalu
			case h265.NALUTypePPS:
				pps = nalu
			}
		}

		data = data[n:]
	}

	if setVideoSize(s, codec.Name, sps) {
		s.Extra = annexb.DecodeAVCC(h264.JoinNALU(vps, sps, pps), false)
	}
}

// setVideoSize inspects a single NAL unit without copying it. Leave the
// previous dimensions intact if it is not a usable SPS.
func setVideoSize(s *Stream, name string, nalu []byte) bool {
	var w, h uint16

	switch name {
	case core.CodecH264:
		if len(nalu) == 0 || nalu[0]&31 != h264.NALUTypeSPS {
			return false
		}
		if ps := h264.DecodeSPS(nalu); ps != nil {
			w, h = ps.Width(), ps.Height()
		}

	case core.CodecH265:
		if len(nalu) < 2 || (nalu[0]>>1)&63 != h265.NALUTypeSPS {
			return false
		}
		if ps := h265.DecodeSPS(nalu); ps != nil {
			w, h = ps.Width(), ps.Height()
		}
	}

	if w == 0 || h == 0 {
		return false
	}

	s.Width, s.Height = w, h
	return true
}
