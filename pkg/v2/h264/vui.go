package h264

import "github.com/AlexxIT/go2rtc/pkg/v2/h26x"

type vuiTiming struct {
	units, scale uint32
	reorder      int8 // -1 when bitstream_restriction_flag is absent
	cpb, dpb     uint8
	fixed        bool
	picStruct    bool
}

// H.264 Annex E.1.1 signals the clock and a bound on display reordering.
// The clock tick measures HRD delays. It is not necessarily a frame period.
func parseVUI(r *h26x.RBSP, set *sps) bool {
	f, t := &set.format, &set.timing
	if r.Bits(1) != 0 {
		idc := r.Bits(8)
		switch {
		case idc == 255:
			f.SARWidth, f.SARHeight = uint16(r.Bits(16)), uint16(r.Bits(16))
			if f.SARWidth == 0 || f.SARHeight == 0 {
				return false
			}
		case idc < uint32(len(sampleAspectRatios)) && idc != 0:
			f.SARWidth, f.SARHeight = sampleAspectRatios[idc][0], sampleAspectRatios[idc][1]
		}
	}
	if r.Bits(1) != 0 { // overscan_info_present_flag
		r.Bits(1)
	}
	if r.Bits(1) != 0 { // video_signal_type_present_flag
		r.Bits(3)
		f.FullRange = r.Bits(1) != 0
		if r.Bits(1) != 0 {
			f.ColourPrimaries, f.TransferCharacteristics, f.MatrixCoefficients =
				uint8(r.Bits(8)), uint8(r.Bits(8)), uint8(r.Bits(8))
		}
	}
	if r.Bits(1) != 0 { // chroma_loc_info_present_flag
		r.UE()
		r.UE()
	}
	if r.Bits(1) != 0 {
		t.units, t.scale = r.Bits(32), r.Bits(32)
		t.fixed = r.Bits(1) != 0
		if t.units == 0 || t.scale == 0 {
			return false
		}
	}
	nalHRD := r.Bits(1) != 0
	if nalHRD {
		if !readHRD(r, t) {
			return false
		}
	}
	vclHRD := r.Bits(1) != 0
	if vclHRD {
		var vcl vuiTiming
		if !readHRD(r, &vcl) || (nalHRD && (vcl.cpb != t.cpb || vcl.dpb != t.dpb)) {
			return false
		}
		t.cpb, t.dpb = vcl.cpb, vcl.dpb
	}
	if nalHRD || vclHRD {
		r.Bits(1) // low_delay_hrd_flag
	}
	t.picStruct = r.Bits(1) != 0
	if r.Bits(1) != 0 { // bitstream_restriction_flag
		r.Bits(1)
		for range 4 {
			r.UE()
		}
		reorder, buffering := r.UE(), r.UE()
		if reorder > buffering || buffering > 16 {
			return false
		}
		t.reorder = int8(reorder)
	}
	return r.Err() == nil
}

func readHRD(r *h26x.RBSP, t *vuiTiming) bool {
	count := r.UE()
	if count > 31 {
		return false
	}
	r.Bits(8) // bit_rate_scale, cpb_size_scale
	for range count + 1 {
		r.UE()
		r.UE()
		r.Bits(1) // cbr_flag
	}
	r.Bits(5) // initial_cpb_removal_delay_length_minus1
	t.cpb, t.dpb = uint8(r.Bits(5))+1, uint8(r.Bits(5))+1
	r.Bits(5) // time_offset_length
	return r.Err() == nil
}

// H.264 Table E-1.
var sampleAspectRatios = [...][2]uint16{
	{}, {1, 1}, {12, 11}, {10, 11}, {16, 11}, {40, 33}, {24, 11}, {20, 11},
	{32, 11}, {80, 33}, {18, 11}, {15, 11}, {64, 33}, {160, 99}, {4, 3}, {3, 2}, {2, 1},
}
