package aac

import (
	"encoding/binary"
	"encoding/hex"

	"github.com/AlexxIT/go2rtc/pkg/bits"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

const RTPPacketVersionAAC = 0

// auTime returns the frame length from AudioSpecificConfig. Keep the
// historical AAC-LC default when the configuration is missing or unsupported.
func auTime(codec *core.Codec) uint32 {
	if codec == nil {
		return AUTime
	}

	conf, err := hex.DecodeString(core.Between(codec.FmtpLine, "config=", ";"))
	if err != nil {
		return AUTime
	}

	r := bits.NewReader(conf)
	objType := r.ReadBits8(5)
	if objType == TypeESCAPE {
		objType = 32 + r.ReadBits8(6)
	}
	if idx := r.ReadBits8(4); idx == 15 {
		r.ReadBits(24) // explicit sampling frequency
	} else if idx >= 13 {
		return AUTime
	}
	r.ReadBits8(4)            // channelConfiguration
	short := r.ReadBit() != 0 // frameLengthFlag
	if r.EOF {
		return AUTime
	}

	switch objType {
	case TypeAACLC:
		if short {
			return 960
		}
	case TypeAACLD, TypeAACELD:
		if short {
			return 480
		}
		return 512
	}
	return AUTime
}

func RTPDepay(codec *core.Codec, handler core.HandlerFunc) core.HandlerFunc {
	duration := auTime(codec)

	return func(packet *rtp.Packet) {
		// support ONLY 2 bytes header size!
		// streamtype=5;profile-level-id=1;mode=AAC-hbr;sizelength=13;indexlength=3;indexdeltalength=3;config=1408
		// https://datatracker.ietf.org/doc/html/rfc3640
		headersSize := rtpAUHeadersSize(packet.Payload)
		// Reject malformed AU-header lengths and sections truncated by the payload.
		if headersSize < 0 || len(packet.Payload) < 2+headersSize {
			// In very rare cases noname cameras may send data not according to the standard
			// Compatibility workaround for cameras that send ADTS directly.
			if IsADTS(packet.Payload) {
				clone := *packet
				clone.Version = RTPPacketVersionAAC
				clone.Payload = clone.Payload[ADTSHeaderSize:]
				handler(&clone)
			}
			return
		}

		//log.Printf("[RTP/AAC] units: %d, size: %4d, ts: %10d, %t", headersSize/2, len(packet.Payload), packet.Timestamp, packet.Marker)

		headers := packet.Payload[2 : 2+headersSize]
		units := packet.Payload[2+headersSize:]

		// The RTP timestamp belongs to the first AU. Subsequent AUs follow
		// at frame-length intervals. Preserve gaps between RTP packets.
		timestamp := packet.Timestamp

		for len(headers) >= 2 {
			unitSize := binary.BigEndian.Uint16(headers) >> 3

			if len(units) < int(unitSize) {
				return
			}

			unit := units[:unitSize]

			headers = headers[2:]
			units = units[unitSize:]

			clone := *packet
			clone.Version = RTPPacketVersionAAC
			clone.Timestamp = timestamp
			if IsADTS(unit) {
				clone.Payload = unit[ADTSHeaderSize:]
			} else {
				clone.Payload = unit
			}
			handler(&clone)

			timestamp += duration
		}
	}
}

func RTPPay(codec *core.Codec, handler core.HandlerFunc) core.HandlerFunc {
	duration := auTime(codec)
	var seq uint16
	var ts uint32
	var started bool
	var start uint32 // source timestamp for zero ts

	return func(packet *rtp.Packet) {
		if packet.Version != RTPPacketVersionAAC {
			handler(packet)
			return
		}
		if len(packet.Payload) > 0x1FFF {
			return
		}

		// Count the frames, because the source timestamps may be rounded or
		// missing. But follow the source over a gap, otherwise the audio would
		// stay behind the video.
		gap := int32(packet.Timestamp - start - ts)
		maxGap := int32(4 * duration)
		switch {
		case !started || gap < -maxGap:
			started = true
			start = packet.Timestamp - ts
		case gap > maxGap:
			ts += uint32(gap)
		}

		// support ONLY one unit in payload
		auSize := uint16(len(packet.Payload))
		// 2 bytes header size + 2 bytes first payload size
		payload := make([]byte, 2+2+auSize)
		payload[1] = 16 // header size in bits
		binary.BigEndian.PutUint16(payload[2:], auSize<<3)
		copy(payload[4:], packet.Payload)

		clone := rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				Marker:         true,
				SequenceNumber: seq,
				Timestamp:      ts,
			},
			Payload: payload,
		}
		handler(&clone)

		seq++
		ts += duration
	}
}

func ADTStoRTP(src []byte) (dst []byte) {
	dst = make([]byte, 2) // header bytes

	for b := src; len(b) > 0; {
		size := adtsFrameSize(b)
		// Check if the next 16-bit AU header fits in AU-headers-length.
		if size == 0 || len(dst)*8 > 0xFFFF {
			return nil
		}

		dst = append(dst, byte(size>>5), byte(size<<3))
		b = b[size:]
	}

	hdrSize := uint16(len(dst) - 2)
	binary.BigEndian.PutUint16(dst, hdrSize<<3) // size in bits
	return append(dst, src...)
}

func RTPTimeSize(b []byte) uint32 {
	// convert RTP header size to units count
	headerSize := rtpAUHeadersSize(b)
	if headerSize < 0 || len(b) < 2+headerSize {
		return 0
	}
	return uint32(headerSize/2) * AUTime
}

func RTPToADTS(codec *core.Codec, handler core.HandlerFunc) core.HandlerFunc {
	adts := CodecToADTS(codec)

	return func(packet *rtp.Packet) {
		src := packet.Payload
		headersSize := rtpAUHeadersSize(src)
		if headersSize < 0 || len(src) < 2+headersSize {
			return
		}
		dst := make([]byte, 0, len(src))

		headers := src[2 : 2+headersSize]
		units := src[2+headersSize:]

		for len(headers) > 0 {
			unitSize := int(binary.BigEndian.Uint16(headers) >> 3)
			headers = headers[2:]
			if unitSize > len(units) {
				return
			}
			unit := units[:unitSize]
			units = units[unitSize:]

			if !IsADTS(unit) {
				i := len(dst)
				dst = append(dst, adts...)
				WriteADTSSize(dst[i:], ADTSHeaderSize+uint16(len(unit)))
			}

			dst = append(dst, unit...)
		}

		clone := *packet
		clone.Version = RTPPacketVersionAAC
		clone.Payload = dst
		handler(&clone)
	}
}

func RTPToCodec(b []byte) *core.Codec {
	headerSize := rtpAUHeadersSize(b)
	if headerSize < 2 || len(b) < 2+headerSize {
		return nil
	}

	unitSize := int(binary.BigEndian.Uint16(b[2:4]) >> 3)
	units := b[2+headerSize:]
	if unitSize > len(units) {
		return nil
	}
	return ADTSToCodec(units[:unitSize])
}

// rtpAUHeadersSize validates the two-byte AU-headers-length field. AAC RTP
// uses 16-bit AU headers (13-bit size and 3-bit index).
func rtpAUHeadersSize(b []byte) int {
	if len(b) < 2 {
		return -1
	}
	bits := binary.BigEndian.Uint16(b)
	// AU headers are 16 bits each, so the section must contain a whole number
	// of them.
	if bits%16 != 0 {
		return -1
	}
	return int(bits / 8)
}
