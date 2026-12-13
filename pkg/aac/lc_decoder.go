package aac

// AAC-LC decoder based on JAAD, by in-somnia, SourceForge SVN revision 157
// (released into the public domain in August 2014).
// https://github.com/dant3/jaad/tree/ce1ac96204

import (
	"errors"
	"fmt"
	"slices"

	"github.com/AlexxIT/go2rtc/pkg/bits"
)

var (
	errLCData        = errors.New("aac: invalid AAC-LC data")
	errLCUnsupported = fmt.Errorf("aac: %w", errors.ErrUnsupported)
)

// Decoder decodes raw AAC-LC access units, 1024 samples per channel, mono or
// stereo. It is stateful and is not safe for concurrent use.
type Decoder struct {
	rate, channels int
	ch             []lcChannel
	ms             [lcBandSlots]bool
	quant          [AUTime]int16
	random         uint32
	fft            [512]complex64
	windowed       [2048]float32
	shortBuf       [256]float32
}

// NewDecoder reads MPEG-4 AudioSpecificConfig (not an ADTS header).
func NewDecoder(conf []byte) (*Decoder, error) {
	r := bits.NewReader(conf)
	if r.ReadBits8(5) != TypeAACLC {
		if r.EOF {
			return nil, errLCData
		}
		return nil, errLCUnsupported
	}
	rate := int(r.ReadBits8(4))
	if rate == 15 {
		hz := r.ReadBits(24)
		rate = -1
		for i := 0; i < 13; i++ {
			if sampleRates[i] == hz {
				rate = i
				break
			}
		}
	}
	channels := int(r.ReadBits8(4))
	if r.EOF {
		return nil, errLCData
	}
	if rate < 0 || rate >= 13 || channels < 1 || channels > 2 {
		return nil, errLCUnsupported
	}
	// GASpecificConfig: frameLengthFlag, dependsOnCoreCoder, extensionFlag.
	if r.ReadBits8(2) != 0 {
		return nil, errLCUnsupported
	}
	if r.ReadBit() != 0 && r.ReadBit() != 0 { // extensionFlag, extensionFlag3
		return nil, errLCUnsupported
	}
	if r.EOF {
		return nil, errLCData
	}
	// Explicit SBR/PS is rejected above; reject implicit signaling in ASC too.
	if lcRemaining(r) >= 16 && r.ReadBits(11) == 0x2b7 {
		if r.ReadBits8(5) != 5 || r.ReadBit() != 0 {
			return nil, errLCUnsupported
		}
		if r.EOF {
			return nil, errLCData
		}
	}
	d := &Decoder{rate: rate, channels: channels, ch: make([]lcChannel, channels)}
	d.Reset()
	return d, nil
}

func (d *Decoder) SampleRate() uint32 { return sampleRates[d.rate] }
func (d *Decoder) Channels() int      { return d.channels }

// FrameSize returns the number of samples per channel.
func (d *Decoder) FrameSize() int { return AUTime }

// Reset clears history after a stream discontinuity.
func (d *Decoder) Reset() {
	for i := range d.ch {
		clear(d.ch[i].overlap[:])
		d.ch[i].prevShape = 0
	}
	d.random = 0x1f2e3d4c
}

// Decode appends interleaved signed 16-bit PCM to dst. On malformed input dst
// and the synthesis history are unchanged. Reuse dst[:0] to avoid allocation.
func (d *Decoder) Decode(dst []int16, src []byte) ([]int16, error) {
	// Match the maximum AU size representable by the RTP AAC-hbr size field.
	if len(src) == 0 || len(src) > 8191 {
		return dst, errLCData
	}
	r := bits.NewReader(src)
	common, found := false, false
	for !r.EOF {
		switch r.ReadBits8(3) {
		case 0: // SCE
			if found || d.channels != 1 {
				return dst, errLCUnsupported
			}
			r.ReadBits8(4)
			if err := d.ch[0].read(r, d.rate, false, false, &d.quant); err != nil {
				return dst, err
			}
			found = true
		case 1: // CPE
			if found || d.channels != 2 {
				return dst, errLCUnsupported
			}
			r.ReadBits8(4)
			common = r.ReadBit() != 0
			clear(d.ms[:])
			if common {
				if err := d.ch[0].info.read(r, d.rate); err != nil {
					return dst, err
				}
				d.ch[1].info = d.ch[0].info
				mask := r.ReadBits8(2)
				if mask == 3 {
					return dst, errLCData
				}
				for g := 0; g < d.ch[0].info.groups; g++ {
					for s := 0; s < d.ch[0].info.maxSFB; s++ {
						d.ms[lcBand(g, s)] = mask == 2 || mask == 1 && r.ReadBit() != 0
					}
				}
			}
			if err := d.ch[0].read(r, d.rate, common, false, &d.quant); err != nil {
				return dst, err
			}
			if err := d.ch[1].read(r, d.rate, common, common, &d.quant); err != nil {
				return dst, err
			}
			found = true
		case 4: // DSE
			r.ReadBits8(4)
			align := r.ReadBit() != 0
			n := int(r.ReadBits8(8))
			if n == 255 {
				n += int(r.ReadBits8(8))
			}
			if align {
				_, left := r.Pos()
				r.ReadBits(left)
			}
			for k := 0; k < n; k++ {
				r.ReadBits8(8)
			}
		case 6: // FIL
			if err := lcSkipFill(r); err != nil {
				return dst, err
			}
		case 7: // END
			if r.EOF || !found || len(r.Left()) != 0 {
				return dst, errLCData
			}
			random := d.random
			if err := d.spectralTools(common); err != nil {
				d.random = random
				return dst, err
			}
			n := len(dst)
			dst = slices.Grow(dst, 1024*d.channels)[:n+1024*d.channels]
			for ch := 0; ch < d.channels; ch++ {
				d.synth(&d.ch[ch], dst[n:], ch)
			}
			return dst, nil
		default:
			return dst, errLCUnsupported // CCE, LFE, PCE
		}
	}
	return dst, errLCData
}

// lcRemaining counts bits without changing the existing bits.Reader API.
func lcRemaining(r *bits.Reader) int {
	_, left := r.Pos()
	return len(r.Left())*8 + int(left)
}

// Fill elements may contain several extensions. Skip DRC metadata, but never
// silently accept an SBR extension as if it were AAC-LC.
func lcSkipFill(r *bits.Reader) error {
	n := int(r.ReadBits8(4))
	if n == 15 {
		n += int(r.ReadBits8(8)) - 1
	}
	end := lcRemaining(r) - 8*n
	if r.EOF || end < 0 {
		return errLCData
	}
	for lcRemaining(r) > end {
		switch r.ReadBits8(4) {
		case 13, 14:
			return errLCUnsupported
		case 11: // dynamic_range_info
			if r.ReadBit() != 0 {
				r.ReadBits8(8)
			} // PCE instance tag and reserved bits
			if r.ReadBit() != 0 { // excluded channels
				for k := 0; ; k++ {
					if k >= 8 {
						return errLCData
					}
					r.ReadBits8(7)
					if r.ReadBit() == 0 {
						break
					}
				}
			}
			bands := 1
			if r.ReadBit() != 0 {
				bands += int(r.ReadBits8(4))
				r.ReadBits8(4)
				for k := 0; k < bands; k++ {
					r.ReadBits8(8)
				}
			}
			if r.ReadBit() != 0 {
				r.ReadBits8(8)
			} // program reference level
			for k := 0; k < bands; k++ {
				r.ReadBits8(8)
			}
		case 2: // data_element: version zero, followed by its byte count
			if r.ReadBits8(4) != 0 {
				return errLCUnsupported
			}
			size := 0
			for {
				k := int(r.ReadBits8(8))
				size += k
				if r.EOF || size > (lcRemaining(r)-end)/8 {
					return errLCData
				}
				if k != 255 {
					break
				}
			}
			for k := 0; k < size; k++ {
				r.ReadBits8(8)
			}
		default: // fill, fill_data or reserved extension: remainder of this element
			for lcRemaining(r) > end && !r.EOF {
				r.ReadBits(byte(min(8, lcRemaining(r)-end)))
			}
		}
		if r.EOF || lcRemaining(r) < end {
			return errLCData
		}
	}
	return nil
}
