package opus

import (
	"errors"
	"time"
)

// DecodeFEC recovers one lost packet from the following packet's SILK LBRR.
// Only complete mono SILK or Hybrid frames with unchanged bandwidth and matching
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
	f, _ := celtFrameFromTOC(packet[0])
	if hybrid {
		rate = 16000
	}
	// Do not attempt recovery across a mode, bandwidth or channel change.
	// Partial LBRR masks and multi-frame packets need additional PLC logic.
	if mode == "celt" || packet[0]&4 != 0 || len(frames) != 1 ||
		len(frames[0]) <= 1 || duration != parseFrameSize(config) ||
		d.decoder.mode != mode || d.decoder.silk.rate != rate ||
		d.decoder.silk.count != 1 || d.decoder.prevRedundancy {
		return 0, nil
	}

	if hybrid && (d.decoder.celt.channels != 1 || d.decoder.celt.end != f.end) {
		return 0, nil
	}

	ms := int(duration / time.Millisecond)
	count, subframes := max(1, ms/20), min(ms, 20)/5
	r := newRangeDecoder(frames[0])
	h := decodeSILKHeader(&r, count, 1)
	if h.lbrr[0] != uint8(1<<count)-1 {
		return 0, nil
	}

	// Unlike skipping redundancy in normal Decode, use the actual previous
	// synthesis history. The first LBRR frame has independent entropy indices.
	next := d.decoder
	var native [960]int16
	n := rate / 200 * subframes
	for i := 0; i < count; i++ {
		var mid, side [320]int16
		next.silk.channels[0].decode(&r, mid[:n], rate, subframes, true, i != 0, i == 0)
		next.silk.stereo.unmix(native[i*n:(i+1)*n], mid[:n], side[:n], [2]int32{}, rate, 1)
	}
	if r.failed || r.tell() > len(r.data)*8 {
		return 0, nil
	}

	// Advance the resampler and SILK prediction state for the recovered frame.
	var pcm [2880]int16
	next.resampler[0].processRate(pcm[:48*ms], native[:n*count], 1, rate)
	if hybrid {
		next.celt.concealHighBand(f, pcm[:48*ms])
	} else {
		next.celt = celtDecoder{}
	}
	next.finalRange = r.rng
	return d.writePCM(dst, pcm[:48*ms], 1, &next)
}
