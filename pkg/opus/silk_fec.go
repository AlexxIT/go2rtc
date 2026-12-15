package opus

import (
	"errors"
	"time"
)

// DecodeFEC recovers one lost packet from the following packet's SILK LBRR.
// Only the first frame of the following packet carries usable LBRR for
// the loss. Earlier missing frames are concealed using native PLC.
// A zero count and nil error means no usable FEC;
// the caller should use Conceal instead. On either failure state is unchanged.
// After recovery, pass the same packet to Decode to decode its regular audio.
func (d *FixedDecoder) DecodeFEC(dst []int16, packet []byte, duration time.Duration) (int, error) {
	if d.rate == 0 {
		return 0, errors.New("opus: uninitialized fixed decoder")
	}
	frames, err := splitFrames(packet)
	if err != nil {
		return 0, err
	}
	config := packet[0] >> 3
	mode := parseMode(config)
	rate := int(parseSampleRate(config))
	hybrid := mode == "hybrid"
	channels := int(parseChannels(packet[0] >> 2 & 1))
	f, _ := celtFrameFromTOC(packet[0])
	if hybrid {
		rate = 16000
	}
	// Do not attempt recovery across a mode, bandwidth or channel change.
	frameDuration := parseFrameSize(config)
	if mode == "celt" || len(frames[0]) <= 1 ||
		duration < frameDuration || duration > 120*time.Millisecond || duration%(10*time.Millisecond) != 0 ||
		d.decoder.mode != mode || d.decoder.silk.rate != rate ||
		d.decoder.silk.count != channels || d.decoder.prevRedundancy {
		return 0, nil
	}

	if hybrid && (d.decoder.celt.channels != channels || d.decoder.celt.end != f.end) {
		return 0, nil
	}

	ms := int(frameDuration / time.Millisecond)
	count, subframes := max(1, ms/20), min(ms, 20)/5
	r := newRangeDecoder(frames[0])
	h := decodeSILKHeader(&r, count, channels)
	// At least one channel must carry redundancy. When mid LBRR is
	// missing, retain the previous stereo predictor.
	if h.lbrr[0]|h.lbrr[1] == 0 {
		return 0, nil
	}

	// Unlike skipping redundancy in normal Decode, use the actual previous
	// synthesis history. Conditional coding applies only across adjacent
	// LBRR frames, not across missing internal SILK frames.
	next := d.decoder
	// LBRR covers the last missing frame only, regardless of packetization.
	// Keep all synthesis and PCM output transactional until FEC succeeds.
	var pcm [11520]int16
	out := pcm[:int(duration*48000/time.Second)*channels]
	prefix := len(out) - 48*ms*channels
	if prefix != 0 {
		if d.plc.lost != 0 {
			return 0, nil
		}
		next.concealSILK(out[:prefix])
	}
	var native [1920]int16
	n := rate / 200 * subframes
	for i := 0; i < count; i++ {
		var mid, side [320]int16
		weights := next.silk.stereo.weights
		midOnly := false
		if channels == 2 && h.lbrr[0]&(1<<i) != 0 {
			weights = decodeSILKStereoWeights(&r)
			if h.lbrr[1]&(1<<i) == 0 {
				midOnly = decodeSILKMidOnly(&r)
			}
		}

		for c, pcm := range [][]int16{mid[:n], side[:n]}[:channels] {
			s := &next.silk.channels[c]
			if h.lbrr[c]&(1<<i) != 0 {
				conditional := i > 0 && h.lbrr[c]&(1<<(i-1)) != 0
				s.decode(&r, pcm, rate, subframes, true, conditional, !conditional)
			} else if s.valid {
				s.conceal(pcm, rate)
			}
		}
		if midOnly {
			// The next coded side frame starts with independent prediction.
			next.silk.channels[1] = silkChannel{}
		}
		next.silk.stereo.unmix(native[i*n*channels:(i+1)*n*channels], mid[:n], side[:n], weights, rate, channels)
	}
	if r.failed || r.tell() > len(r.data)*8 {
		return 0, nil
	}

	// Advance the resampler and SILK prediction state for the recovered frame.
	tail := out[prefix:]
	for c := 0; c < channels; c++ {
		next.resampler[c].processRate(tail[c:], native[c:n*count*channels], channels, rate)
	}
	if hybrid {
		next.celt.concealNoise(f, tail, tail)
	} else {
		next.celt = celtDecoder{}
	}
	next.finalRange = r.rng
	return d.writePCM(dst, out, channels, &next)
}
