package opus

import (
	"errors"
	"time"
)

// DecodeFEC recovers one lost packet from the following packet's SILK LBRR.
// SILK or Hybrid frames with unchanged bandwidth and matching
// duration are supported. A zero count and nil error means no usable FEC;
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
	// Multi-frame Opus packets are not supported.
	if mode == "celt" || len(frames) != 1 ||
		len(frames[0]) <= 1 || duration != parseFrameSize(config) ||
		d.decoder.mode != mode || d.decoder.silk.rate != rate ||
		d.decoder.silk.count != channels || d.decoder.prevRedundancy {
		return 0, nil
	}

	if hybrid && (d.decoder.celt.channels != channels || d.decoder.celt.end != f.end) {
		return 0, nil
	}

	ms := int(duration / time.Millisecond)
	count, subframes := max(1, ms/20), min(ms, 20)/5
	r := newRangeDecoder(frames[0])
	h := decodeSILKHeader(&r, count, channels)
	// Require the last mid frame: approximate PLC at the end of a packet
	// leaves unreliable prediction history for the next regular frame.
	// Side LBRR also needs its corresponding mid stereo predictor.
	if h.lbrr[0]&(1<<(count-1)) == 0 || h.lbrr[1]&^h.lbrr[0] != 0 {
		return 0, nil
	}

	// Unlike skipping redundancy in normal Decode, use the actual previous
	// synthesis history. Conditional coding applies only across adjacent
	// LBRR frames, not across missing internal SILK frames.
	next := d.decoder
	var native [1920]int16
	var plc [2]pcmPLC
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
				plc[c] = pcmPLC{}
			} else if s.valid {
				s.concealFEC(pcm, rate, &plc[c])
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
	var pcm [5760]int16
	out := pcm[:48*ms*channels]
	for c := 0; c < channels; c++ {
		next.resampler[c].processRate(out[c:], native[c:n*count*channels], channels, rate)
	}
	if hybrid {
		next.celt.concealHighBand(f, out)
	} else {
		next.celt = celtDecoder{}
	}
	next.finalRange = r.rng
	return d.writePCM(dst, out, channels, &next)
}
