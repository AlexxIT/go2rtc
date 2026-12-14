package h265

import (
	"bytes"

	"github.com/AlexxIT/go2rtc/pkg/bits"
)

// http://www.itu.int/rec/T-REC-H.265

//goland:noinspection GoSnakeCaseUsage
type SPS struct {
	sps_video_parameter_set_id   uint8
	sps_max_sub_layers_minus1    uint8
	sps_temporal_id_nesting_flag byte

	general_profile_space               uint8
	general_tier_flag                   byte
	general_profile_idc                 uint8
	general_profile_compatibility_flags uint32

	general_level_idc              uint8
	sub_layer_profile_present_flag []byte
	sub_layer_level_present_flag   []byte

	sps_seq_parameter_set_id   uint32
	chroma_format_idc          uint32
	separate_colour_plane_flag byte

	pic_width_in_luma_samples  uint32
	pic_height_in_luma_samples uint32
	conf_win_left_offset       uint32
	conf_win_right_offset      uint32
	conf_win_top_offset        uint32
	conf_win_bottom_offset     uint32
}

// Size returns the cropped frame dimensions, or zero for an invalid size.
func (s *SPS) Size() (uint16, uint16) {
	// Conformance window offsets are expressed in chroma subsampling units.
	x, y := uint64(1), uint64(1)
	switch s.chroma_format_idc {
	case 1:
		x, y = 2, 2
	case 2:
		x = 2
	}

	width := uint64(s.pic_width_in_luma_samples)
	height := uint64(s.pic_height_in_luma_samples)
	cropX := x * (uint64(s.conf_win_left_offset) + uint64(s.conf_win_right_offset))
	cropY := y * (uint64(s.conf_win_top_offset) + uint64(s.conf_win_bottom_offset))
	if cropX >= width || cropY >= height || width-cropX > 65535 || height-cropY > 65535 {
		return 0, 0
	}

	return uint16(width - cropX), uint16(height - cropY)
}

func (s *SPS) Profile() string {
	if s.general_profile_space != 0 {
		return ""
	}
	switch s.general_profile_idc {
	case 1:
		return "Main"
	case 2:
		return "Main 10"
	case 3:
		return "Main Still Picture"
	case 4:
		return "Rext"
	}
	return ""
}

func (s *SPS) Level() byte {
	return s.general_level_idc
}

func DecodeSPS(nalu []byte) *SPS {
	if len(nalu) < 2 || nalu[0]&0xFE != NALUTypeSPS<<1 || nalu[1]&7 == 0 {
		return nil
	}

	rbsp := bytes.ReplaceAll(nalu[2:], []byte{0, 0, 3}, []byte{0, 0})

	r := bits.NewReader(rbsp)
	s := &SPS{}

	s.sps_video_parameter_set_id = r.ReadBits8(4)
	s.sps_max_sub_layers_minus1 = r.ReadBits8(3)
	s.sps_temporal_id_nesting_flag = r.ReadBit()
	if s.sps_max_sub_layers_minus1 > 6 {
		return nil
	}

	s.profile_tier_level(r)

	s.sps_seq_parameter_set_id = r.ReadUEGolomb()
	s.chroma_format_idc = r.ReadUEGolomb()
	if s.chroma_format_idc > 3 {
		return nil
	}
	if s.chroma_format_idc == 3 {
		s.separate_colour_plane_flag = r.ReadBit()
	}

	s.pic_width_in_luma_samples = r.ReadUEGolomb()
	s.pic_height_in_luma_samples = r.ReadUEGolomb()

	if r.ReadBit() != 0 { // conformance_window_flag
		s.conf_win_left_offset = r.ReadUEGolomb()
		s.conf_win_right_offset = r.ReadUEGolomb()
		s.conf_win_top_offset = r.ReadUEGolomb()
		s.conf_win_bottom_offset = r.ReadUEGolomb()
	}

	//...

	if r.EOF {
		return nil
	}

	return s
}

// Profile-specific constraints occupy the same 48 bits for all profiles.
// We only need to read past them to reach the SPS dimensions.
//
//goland:noinspection GoSnakeCaseUsage
func (s *SPS) profile_tier_level(r *bits.Reader) {
	s.general_profile_space = r.ReadBits8(2)
	s.general_tier_flag = r.ReadBit()
	s.general_profile_idc = r.ReadBits8(5)

	s.general_profile_compatibility_flags = r.ReadBits(32)
	_ = r.ReadBits64(48) // constraint indicator flags

	s.general_level_idc = r.ReadBits8(8)

	s.sub_layer_profile_present_flag = make([]byte, s.sps_max_sub_layers_minus1)
	s.sub_layer_level_present_flag = make([]byte, s.sps_max_sub_layers_minus1)

	for i := byte(0); i < s.sps_max_sub_layers_minus1; i++ {
		s.sub_layer_profile_present_flag[i] = r.ReadBit()
		s.sub_layer_level_present_flag[i] = r.ReadBit()
	}

	if s.sps_max_sub_layers_minus1 > 0 {
		for i := s.sps_max_sub_layers_minus1; i < 8; i++ {
			_ = r.ReadBits8(2) // reserved_zero_2bits
		}
	}

	for i := byte(0); i < s.sps_max_sub_layers_minus1; i++ {
		if s.sub_layer_profile_present_flag[i] != 0 {
			// Profile, compatibility and constraint flags: 88 bits.
			r.ReadBytes(11)
		}

		if s.sub_layer_level_present_flag[i] != 0 {
			_ = r.ReadBits8(8)
		}
	}
}
