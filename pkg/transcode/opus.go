package transcode

import (
	"strconv"
	"strings"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/opus"
	"github.com/pion/rtp"
)

// opusEncoderFormat chooses the PCM format and total bitrate independently
// of the negotiated 48 kHz RTP clock and SDP channel count.
func opusEncoderFormat(dst, src *core.Codec) (rate uint32, channels, bitrate int) {
	rate = opusEncoderRate(src.SampleRate())
	channels = int(max(dst.Channels, 1))
	var maxBitrate int

	if dst.IsRTP() {
		// RFC 7587: receive-only preferences; stereo defaults to mono.
		stereo := false
		for _, param := range strings.Split(dst.FmtpLine, ";") {
			key, value, ok := strings.Cut(param, "=")
			if !ok {
				continue
			}
			value = strings.TrimSpace(value)
			n, err := strconv.Atoi(value)
			if err != nil {
				continue
			}

			switch strings.ToLower(strings.TrimSpace(key)) {
			case "stereo":
				if n == 0 || n == 1 {
					stereo = n == 1
				}
			case "maxaveragebitrate":
				if n >= 6000 && n <= 510000 {
					maxBitrate = n
				}
			case "maxplaybackrate":
				if n >= 8000 && n <= 48000 {
					// CELT NB/WB/SWB/FB cover 4/8/12/20 kHz respectively.
					// Use the widest supported bandwidth within the limit.
					switch {
					case n < 16000:
						rate = min(rate, 8000)
					case n < 24000:
						rate = min(rate, 16000)
					case n < 40000:
						rate = min(rate, 24000)
					}
				}
			}
		}
		if stereo {
			channels = min(channels, int(max(src.Channels, 1)))
		} else {
			channels = 1
		}
	}

	// Keep the camera defaults unless the receiver requires fewer bits.
	bitrate = 32000
	switch rate {
	case 8000:
		bitrate = 16000
	case 16000:
		bitrate = 24000
	}
	bitrate *= channels
	if maxBitrate != 0 {
		// Each byte in a 20 ms packet costs 400 bit/s, including the TOC.
		// Round down so NewCELTEncoder cannot round above the limit.
		bitrate = min(bitrate, maxBitrate/400*400)
	}
	return
}

// Choose the smallest supported CELT input rate that preserves the source
// bandwidth. G.722's actual PCM rate is supplied by Codec.SampleRate.
func opusEncoderRate(rate uint32) uint32 {
	switch {
	case rate <= 8000:
		return 8000
	case rate <= 16000:
		return 16000
	case rate <= 24000:
		return 24000
	default:
		return 48000
	}
}

func newOpusEncoder(rate uint32, channels, bitrate int, emit func([]byte, uint32)) func([]int16) {
	encoder, err := opus.NewCELTEncoder(int(rate), channels, bitrate)
	if err != nil {
		return nil
	}

	// Opus uses a 48 kHz RTP clock and 20 ms frames (960 ticks).
	frameSize := encoder.FrameSamples()
	frame := make([]int16, 0, frameSize)
	return func(samples []int16) {
		for len(samples) > 0 {
			n := min(frameSize-len(frame), len(samples))
			frame = append(frame, samples[:n]...)
			samples = samples[n:]

			if len(frame) < frameSize {
				continue
			}

			payload := make([]byte, encoder.PacketSize())
			n, err := encoder.Encode(payload, frame)
			frame = frame[:0]
			if err == nil {
				emit(payload[:n], 960)
			}
		}
	}
}

// newOpusDecoder emits decoded PCM and, for RTP input, conceals short losses
// before decoding the next received packet. No jitter buffer is introduced.
func newOpusDecoder(codec *core.Codec, emit func([]int16)) func([]byte, *rtp.Header) {
	channels := int(max(codec.Channels, 1))
	decoder, err := opus.NewDecoder(48000, channels)
	if err != nil {
		return nil
	}

	// An Opus packet may contain up to 120 ms of audio.
	pcm := make([]int16, 5760*channels)
	var tracked bool
	var ssrc, nextTS uint32
	var nextSeq uint16

	return func(payload []byte, header *rtp.Header) {
		// Raw payloads (including Bytes) have no usable RTP sequence number.
		track := codec.IsRTP() && header != nil && header.Version == 2
		if !track {
			tracked = false
		} else if tracked && header.SSRC != ssrc {
			// Do not carry PLC history between RTP sources.
			decoder.Reset()
			tracked = false
		}

		if track && tracked {
			// Signed differences handle wraparound and reject late packets.
			missing := int16(header.SequenceNumber - nextSeq)
			if missing < 0 {
				return
			}

			// DTX may jump timestamps without skipping sequence numbers.
			// Only recover plausible gaps of at most 120 ms, in 2.5 ms steps.
			gap := int32(header.Timestamp - nextTS)
			if missing > 0 && gap >= int32(missing)*120 && gap <= 5760 && gap%120 == 0 && opus.PacketSamples(payload) != 0 {
				duration := time.Duration(gap) * time.Second / 48000
				// LBRR can recover the immediately preceding packet only.
				var n int
				if missing == 1 {
					n, _ = decoder.DecodeFEC(pcm, payload, duration)
				}
				if n == 0 {
					n, _ = decoder.Conceal(pcm, duration)
				}
				if n != 0 {
					emit(pcm[:n])
					// Do not conceal the same gap again if Decode fails below.
					nextSeq, nextTS = header.SequenceNumber, header.Timestamp
				}
			}
		}

		n, err := decoder.Decode(pcm, payload)
		if err != nil {
			return
		}

		if track {
			ssrc = header.SSRC
			nextSeq = header.SequenceNumber + 1
			nextTS = header.Timestamp + uint32(n/channels)
			tracked = true
		}
		emit(pcm[:n])
	}
}
