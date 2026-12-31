package reolink

import (
	"encoding/binary"
	"math"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
)

const talkQuietFloor = 16

// talkQuiet recognizes only the digital floor, including G.711 silence codes.
// PCM payload alignment is checked by Write before this scan.
func talkQuiet(payload []byte, codec string) bool {
	for i := 0; i < len(payload); i++ {
		var sample int16
		switch codec {
		case core.CodecPCMA:
			sample = pcm.PCMAtoPCM(payload[i])
		case core.CodecPCMU:
			sample = pcm.PCMUtoPCM(payload[i])
		case core.CodecPCM:
			sample = int16(binary.BigEndian.Uint16(payload[i:]))
			i++
		case core.CodecPCML:
			sample = int16(binary.LittleEndian.Uint16(payload[i:]))
			i++
		}
		if sample < -talkQuietFloor || sample > talkQuietFloor {
			return false
		}
	}
	return true
}

func talkTranscode(codec *core.Codec, targetRate uint32) func([]byte) []int16 {
	name := codec.Name
	sourceRate, outputRate := uint64(codec.ClockRate), uint64(targetRate)
	var phase uint64
	var sum int64
	return func(src []byte) []int16 {
		var samples []int16
		switch name {
		case core.CodecPCMA:
			samples = make([]int16, len(src))
			for i, sample := range src {
				samples[i] = pcm.PCMAtoPCM(sample)
			}
		case core.CodecPCMU:
			samples = make([]int16, len(src))
			for i, sample := range src {
				samples[i] = pcm.PCMUtoPCM(sample)
			}
		case core.CodecPCM:
			samples = make([]int16, len(src)/2)
			for i := range samples {
				samples[i] = int16(binary.BigEndian.Uint16(src[2*i:]))
			}
		case core.CodecPCML:
			samples = make([]int16, len(src)/2)
			for i := range samples {
				samples[i] = int16(binary.LittleEndian.Uint16(src[2*i:]))
			}
		default:
			panic("reolink: unsupported talkback codec " + name)
		}
		if sourceRate == outputRate {
			return samples
		}
		// Write bounds the packet before decoding. The count fits even with
		// uint32 rates, and a weighted int16 sum fits in int64.
		dst := make([]int16, 0, (uint64(len(samples))*outputRate+phase)/sourceRate)
		for _, sample := range samples {
			if sourceRate < outputRate {
				phase += outputRate
				for phase >= sourceRate {
					dst = append(dst, sample)
					phase -= sourceRate
				}
				continue
			}
			// Integrate each input sample over its overlap with output bins.
			// Carry the partial bin across packets without emitting padding.
			for remaining := outputRate; remaining > 0; {
				weight := min(remaining, sourceRate-phase)
				sum += int64(sample) * int64(weight)
				phase += weight
				remaining -= weight
				if phase == sourceRate {
					dst = append(dst, int16(sum/int64(sourceRate)))
					phase, sum = 0, 0
				}
			}
		}
		return dst
	}
}

// 31-tap halfband interpolation, independently derived from
// 2*sin(pi*d/2)/(pi*d) * I0(4*sqrt(1-(d/15)^2))/I0(4), d=k-15.
// I0(x) was evaluated offline as sum((x*x/4)^j/(j!)^2), j=0..29.
// The even taps are normalized to sum to one. The other phase is a unit
// center tap, giving unity DC in both phases and 15/16000 seconds delay.
var talkHalfband = [16]float64{
	-0.0037610384125486, 0.0098619747882836, -0.0200065825258646, 0.0360257783264360,
	-0.0613834132980222, 0.1047723261864593, -0.1982336791085952, 0.6327246340438517,
	0.6327246340438517, -0.1982336791085952, 0.1047723261864593, -0.0613834132980222,
	0.0360257783264360, -0.0200065825258646, 0.0098619747882836, -0.0037610384125486,
}

type talkInterpolator struct {
	history [16]int16
}

func (f *talkInterpolator) convert(src []int16) []int16 {
	dst := make([]int16, len(src)*2)
	for i, input := range src {
		copy(f.history[1:], f.history[:15])
		f.history[0] = input
		var sample float64
		for j, coefficient := range talkHalfband {
			sample += coefficient * float64(f.history[j])
		}
		sample = math.Max(-32768, math.Min(32767, math.Round(sample)))
		dst[2*i] = int16(sample)
		dst[2*i+1] = f.history[7]
	}
	return dst
}
