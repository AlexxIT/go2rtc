package h264

import "github.com/AlexxIT/go2rtc/pkg/v2/h26x"

type sps struct {
	nal             []byte
	format          AVCFormat
	timing          vuiTiming
	id              uint8
	frameBits       uint8
	pocType         uint8
	pocBits         uint8
	separatePlanes  bool
	deltaAlwaysZero bool
	frameOnly       bool
}

func parseSPS(r *h26x.RBSP, profile uint32) (sps, error) {
	set := sps{
		format: AVCFormat{Profile: uint8(profile), ChromaFormat: 1, LumaDepth: 8, ChromaDepth: 8,
			SARWidth: 1, SARHeight: 1, ColourPrimaries: 2, TransferCharacteristics: 2, MatrixCoefficients: 2},
		timing: vuiTiming{reorder: -1},
	}
	switch profile {
	case 44, 83, 86, 100, 110, 118, 122, 128, 134, 135, 138, 139, 144, 244:
		chroma := r.UE()
		if chroma > 3 {
			return sps{}, errSPS
		}
		if chroma == 3 {
			set.separatePlanes = r.Bits(1) != 0
		}
		luma, chromaDepth := r.UE(), r.UE()
		if luma > 6 || chromaDepth > 6 {
			return sps{}, errSPS
		}
		set.format.ChromaFormat = uint8(chroma)
		set.format.LumaDepth, set.format.ChromaDepth = uint8(luma)+8, uint8(chromaDepth)+8
		r.Bits(1) // qpprime_y_zero_transform_bypass_flag
		if r.Bits(1) != 0 {
			count := 8
			if chroma == 3 {
				count = 12
			}
			for i := range count {
				if r.Bits(1) != 0 && !skipScalingList(r, i) {
					return sps{}, errSPS
				}
			}
		}
	}

	frameBits, pocType := r.UE(), r.UE()
	if frameBits > 12 || pocType > 2 {
		return sps{}, errSPS
	}
	set.frameBits = uint8(frameBits) + 4
	set.pocType = uint8(pocType)
	switch pocType {
	case 0:
		pocBits := r.UE()
		if pocBits > 12 {
			return sps{}, errSPS
		}
		set.pocBits = uint8(pocBits) + 4
	case 1:
		set.deltaAlwaysZero = r.Bits(1) != 0
		r.SE() // offset_for_non_ref_pic
		r.SE() // offset_for_top_to_bottom_field
		count := r.UE()
		if count > 255 {
			return sps{}, errSPS
		}
		for range count {
			r.SE() // offset_for_ref_frame
		}
	}
	r.UE()    // max_num_ref_frames
	r.Bits(1) // gaps_in_frame_num_value_allowed_flag
	mbWidth, mbHeight := r.UE(), r.UE()
	set.frameOnly = r.Bits(1) != 0
	frameFactor := uint64(1)
	if !set.frameOnly {
		r.Bits(1) // mb_adaptive_frame_field_flag
		frameFactor = 2
	}
	r.Bits(1) // direct_8x8_inference_flag
	width, height := 16*(uint64(mbWidth)+1), 16*frameFactor*(uint64(mbHeight)+1)
	if r.Bits(1) != 0 {
		// H.264 §7.4.2.1.1 uses luma samples per crop unit, with
		// different vertical units for field coding and 4:2:0.
		x, y := uint64(1), frameFactor
		if !set.separatePlanes {
			switch set.format.ChromaFormat {
			case 1:
				x, y = 2, 2*y
			case 2:
				x = 2
			}
		}
		dx := x * (uint64(r.UE()) + uint64(r.UE()))
		dy := y * (uint64(r.UE()) + uint64(r.UE()))
		if dx >= width || dy >= height {
			return sps{}, errSPS
		}
		width, height = width-dx, height-dy
	}
	if width > 65535 || height > 65535 {
		return sps{}, errSPS
	}
	set.format.Width, set.format.Height = uint16(width), uint16(height)
	if r.Bits(1) != 0 && !parseVUI(r, &set) {
		return sps{}, errSPS
	}
	if r.Err() != nil || r.TrailingBits() != nil {
		return sps{}, errSPS
	}
	return set, nil
}

func skipScalingList(r *h26x.RBSP, index int) bool {
	size := 16
	if index >= 6 {
		size = 64
	}
	last, next := int32(8), int32(8)
	for range size {
		if next != 0 {
			delta := r.SE()
			if r.Err() != nil || delta < -128 || delta > 127 {
				return false
			}
			next = (last + delta + 256) % 256
		}
		if next != 0 {
			last = next
		}
	}
	return true
}
