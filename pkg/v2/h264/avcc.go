package h264

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"slices"
)

var errAVCConfig = errors.New("h264: invalid or incompatible AVC decoder configuration")

// AVCFormat describes a decoder configuration or the active SPS of a picture.
// Width and Height are cropped luma dimensions. For a record with multiple
// sizes they give the largest width and height in the record.
type AVCFormat struct {
	Width, Height                                                uint16
	SARWidth, SARHeight                                          uint16
	Profile, Compatibility, Level                                uint8
	ChromaFormat, LumaDepth, ChromaDepth                         uint8
	ColourPrimaries, TransferCharacteristics, MatrixCoefficients uint8
	FullRange                                                    bool
}

// Format reports the active picture's SPS metadata, without parsing AVCC.
func (au AccessUnit) Format() (AVCFormat, bool) {
	if au.info.first.sps == nil {
		return AVCFormat{}, false
	}
	return au.info.first.sps.format, true
}

// AVCConfig is an immutable AVCDecoderConfigurationRecord with four-byte NAL
// lengths. It retains parameter-set snapshots and can be shared.
type AVCConfig struct {
	format AVCFormat
	sps    []*sps
	pps    []*pps
}

// NewAVCConfig collects the active parameter sets of one or more pictures.
// Multiple versions of the same ID cannot coexist in one configuration.
func NewAVCConfig(pictures ...AccessUnit) (AVCConfig, error) {
	var c AVCConfig
	if len(pictures) == 0 {
		return c, errAVCConfig
	}
	for _, au := range pictures {
		s, p := au.info.first.sps, au.info.first.pps
		if s == nil || p == nil {
			return AVCConfig{}, errAVCConfig
		}
		for _, old := range c.sps {
			if old.id == s.id && !bytes.Equal(old.nal, s.nal) {
				return AVCConfig{}, errAVCConfig
			}
		}
		for _, old := range c.pps {
			if old.id == p.id && !bytes.Equal(old.nal, p.nal) {
				return AVCConfig{}, errAVCConfig
			}
		}
		var err error
		c, err = c.With(au)
		if err != nil {
			return AVCConfig{}, err
		}
	}
	return c, nil
}

// Format reports the decoder properties present in the record. A parsed
// record with no SPS has no dimensions or VUI properties.
func (c AVCConfig) Format() AVCFormat { return c.format }

// AddAVCConfig seeds the parser with already parsed out-of-band sets.
// Matching IDs are replaced. Earlier snapshots remain valid.
func (p *Parser) AddAVCConfig(c AVCConfig) {
	for _, s := range c.sps {
		p.sps[s.id] = s
	}
	for _, set := range c.pps {
		p.pps[set.id] = set
	}
}

// Equal compares the advertised format and immutable parameter-set versions.
func (c AVCConfig) Equal(other AVCConfig) bool {
	return c.format == other.format &&
		slices.EqualFunc(c.sps, other.sps, func(a, b *sps) bool { return a == b || bytes.Equal(a.nal, b.nal) }) &&
		slices.EqualFunc(c.pps, other.pps, func(a, b *pps) bool { return a == b || bytes.Equal(a.nal, b.nal) })
}

// Contains reports whether this exact active pair is in the record.
func (c AVCConfig) Contains(au AccessUnit) bool {
	h := &au.info.first
	if h.sps == nil || h.pps == nil {
		return false
	}
	for _, s := range c.sps {
		if s == h.sps || (s.id == h.sps.id && bytes.Equal(s.nal, h.sps.nal)) {
			for _, p := range c.pps {
				if p == h.pps || (p.id == h.pps.id && bytes.Equal(p.nal, h.pps.nal)) {
					return true
				}
			}
			break
		}
	}
	return false
}

// With creates a configuration containing the picture's current parameter
// set versions. It replaces matching IDs and retains compatible other IDs.
func (c AVCConfig) With(au AccessUnit) (AVCConfig, error) {
	h := &au.info.first
	if h.sps == nil || h.pps == nil || len(h.sps.nal) > math.MaxUint16 || len(h.pps.nal) > math.MaxUint16 {
		return AVCConfig{}, errAVCConfig
	}
	if c.Contains(au) {
		return c, nil
	}

	ss := append(make([]*sps, 0, len(c.sps)+1), c.sps...)
	ps := append(make([]*pps, 0, len(c.pps)+1), c.pps...)
	i, found := slices.BinarySearchFunc(ss, h.sps.id, func(s *sps, id uint8) int { return int(s.id) - int(id) })
	if found {
		ss[i] = h.sps
	} else {
		ss = slices.Insert(ss, i, h.sps)
	}
	i, found = slices.BinarySearchFunc(ps, h.pps.id, func(p *pps, id uint8) int { return int(p.id) - int(id) })
	if found {
		ps[i] = h.pps
	} else {
		ps = slices.Insert(ps, i, h.pps)
	}
	f, ok := configFormat(ss)
	if !ok || len(ss) > 31 || len(ps) > 255 {
		return AVCConfig{}, errAVCConfig
	}
	return AVCConfig{format: f, sps: ss, pps: ps}, nil
}

func configFormat(sets []*sps) (AVCFormat, bool) {
	f := sets[0].format
	for _, s := range sets[1:] {
		v := s.format
		if v.Profile != f.Profile || v.ChromaFormat != f.ChromaFormat ||
			v.LumaDepth != f.LumaDepth || v.ChromaDepth != f.ChromaDepth ||
			v.ColourPrimaries != f.ColourPrimaries || v.TransferCharacteristics != f.TransferCharacteristics ||
			v.MatrixCoefficients != f.MatrixCoefficients || v.FullRange != f.FullRange ||
			v.SARWidth != f.SARWidth || v.SARHeight != f.SARHeight {
			return AVCFormat{}, false
		}
		f.Compatibility &= v.Compatibility
		f.Level = max(f.Level, v.Level)
		f.Width, f.Height = max(f.Width, v.Width), max(f.Height, v.Height)
	}
	return f, validConfigFormat(f)
}

func validConfigFormat(f AVCFormat) bool {
	return f.Profile != 0 && f.Level != 0 && f.Compatibility&3 == 0 && f.ChromaFormat <= 3 &&
		f.LumaDepth >= 8 && f.LumaDepth <= 12 && f.ChromaDepth >= 8 && f.ChromaDepth <= 12
}

func extendedConfig(profile uint8) bool { return profile != 66 && profile != 77 && profile != 88 }

// InBand returns a record describing the format with no initial parameter
// sets. Use it when the sample entry permits in-band configuration.
func (c AVCConfig) InBand() AVCConfig { return AVCConfig{format: c.format} }

// MarshalBinary encodes ISO/IEC 14496-15:2024 §5.3.2.1.
func (c AVCConfig) MarshalBinary() ([]byte, error) {
	f := c.format
	if !validConfigFormat(f) {
		return nil, errAVCConfig
	}
	n := 7
	for _, s := range c.sps {
		n += 2 + len(s.nal)
	}
	for _, p := range c.pps {
		n += 2 + len(p.nal)
	}
	if extendedConfig(f.Profile) {
		n += 4
	}
	b := make([]byte, 0, n)
	b = append(b, 1, f.Profile, f.Compatibility, f.Level, 0xff, 0xe0|byte(len(c.sps)))
	for _, s := range c.sps {
		b = append(binary.BigEndian.AppendUint16(b, uint16(len(s.nal))), s.nal...)
	}
	b = append(b, byte(len(c.pps)))
	for _, p := range c.pps {
		b = append(binary.BigEndian.AppendUint16(b, uint16(len(p.nal))), p.nal...)
	}
	if extendedConfig(f.Profile) {
		b = append(b, 0xfc|f.ChromaFormat, 0xf8|(f.LumaDepth-8), 0xf8|(f.ChromaDepth-8), 0)
	}
	return b, nil
}

// ParseAVCConfig reads a record without retaining the supplied bytes. This
// single-layer pipeline supports SPS and PPS arrays with four-byte NAL
// lengths. It rejects SPS extensions and other NAL types in these arrays.
func ParseAVCConfig(data []byte) (AVCConfig, error) {
	if len(data) < 7 || data[0] != 1 || data[4] != 0xff || data[5]&0xe0 != 0xe0 {
		return AVCConfig{}, errAVCConfig
	}
	f := AVCFormat{Profile: data[1], Compatibility: data[2], Level: data[3], ChromaFormat: 1, LumaDepth: 8, ChromaDepth: 8}
	countSPS := int(data[5] & 31)
	data = data[6:]

	var c AVCConfig
	var p Parser
	var ok bool
	last := -1
	for range countSPS {
		var nal []byte
		nal, data, ok = readConfigNAL(data, nalSPS)
		if !ok || p.addParameterSet(nalSPS, nal) != nil {
			return AVCConfig{}, errAVCConfig
		}
		id := int(parameterSetID(nal))
		if id <= last {
			return AVCConfig{}, errAVCConfig
		}
		last = id
		c.sps = append(c.sps, p.sps[id])
	}
	if len(data) == 0 {
		return AVCConfig{}, errAVCConfig
	}

	countPPS := int(data[0])
	data = data[1:]
	last = -1
	for range countPPS {
		var nal []byte
		nal, data, ok = readConfigNAL(data, nalPPS)
		if !ok || p.addParameterSet(nalPPS, nal) != nil {
			return AVCConfig{}, errAVCConfig
		}
		id := int(parameterSetID(nal))
		if id <= last {
			return AVCConfig{}, errAVCConfig
		}
		last = id
		c.pps = append(c.pps, p.pps[id])
	}

	if extendedConfig(f.Profile) {
		if len(data) != 4 || data[0]&0xfc != 0xfc || data[1]&0xf8 != 0xf8 || data[2]&0xf8 != 0xf8 || data[3] != 0 {
			return AVCConfig{}, errAVCConfig
		}
		f.ChromaFormat, f.LumaDepth, f.ChromaDepth = data[0]&3, (data[1]&7)+8, (data[2]&7)+8
		data = data[4:]
	}
	if len(data) != 0 || !validConfigFormat(f) {
		return AVCConfig{}, errAVCConfig
	}
	if len(c.sps) != 0 {
		parsed, ok := configFormat(c.sps)
		if !ok || f.Profile != parsed.Profile || f.Level < parsed.Level || f.Compatibility&^parsed.Compatibility != 0 ||
			f.ChromaFormat != parsed.ChromaFormat || f.LumaDepth != parsed.LumaDepth || f.ChromaDepth != parsed.ChromaDepth {
			return AVCConfig{}, errAVCConfig
		}
		parsed.Compatibility, parsed.Level = f.Compatibility, f.Level
		f = parsed
	}
	c.format = f
	return c, nil
}

func readConfigNAL(data []byte, typ byte) (nal, rest []byte, ok bool) {
	if len(data) < 2 {
		return nil, nil, false
	}
	n := int(binary.BigEndian.Uint16(data))
	if n == 0 || n > len(data)-2 {
		return nil, nil, false
	}
	nal = data[2 : 2+n]
	got, err := nalType(nal)
	return nal, data[2+n:], err == nil && got == typ
}
