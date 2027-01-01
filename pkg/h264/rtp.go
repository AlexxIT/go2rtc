package h264

import (
	"bytes"
	"encoding/binary"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

const RTPPacketVersionAVC = 0

const PSMaxSize = 128 // the biggest SPS I've seen is 48 (EZVIZ CS-CV210)

func RTPDepay(codec *core.Codec, handler core.HandlerFunc) core.HandlerFunc {
	depack := &codecs.H264Packet{IsAVC: true}

	sps, pps := GetParameterSet(codec.FmtpLine)
	ps := JoinNALU(sps, pps)

	buf := make([]byte, 0, 512*1024) // 512K

	var inFU bool       // an unfinished FU-A NAL unit is being assembled
	var fuSeqNum uint16 // sequence number of the last FU-A fragment

	return func(packet *rtp.Packet) {
		//log.Printf("[RTP] codec: %s, nalu: %2d, size: %6d, ts: %10d, pt: %2d, ssrc: %d, seq: %d, %v", codec.Name, packet.Payload[0]&0x1F, len(packet.Payload), packet.Timestamp, packet.PayloadType, packet.SSRC, packet.SequenceNumber, packet.Marker)

		data := packet.Payload

		// FU-A packets have a two-byte header and NAL unit type 28.
		isFU := len(data) >= 2 && data[0]&0x1F == fuaNALUType

		// Drop an unfinished FU-A if:
		// - a different NAL unit arrives;
		// - a new FU-A starts (Start bit, 0x80);
		// - an RTP fragment is lost or arrives out of order.
		if inFU && (!isFU || data[1]&0x80 != 0 || packet.SequenceNumber != fuSeqNum+1) {
			// Recreate the depacketizer to discard Pion's internal FU-A buffer.
			depack = &codecs.H264Packet{IsAVC: true}
			buf = buf[:0]
			inFU = false
		}

		if isFU {
			// Pion doesn't check the Start bit and may produce a headless IDR
			// when a consumer joins the stream in the middle of a NAL unit.
			// Ignore continuation and end fragments until a start fragment arrives.
			if !inFU && data[1]&0x80 == 0 {
				buf = buf[:0]
				return
			}

			// Keep the FU-A active until the End bit (0x40) is set.
			inFU = data[1]&0x40 == 0
			fuSeqNum = packet.SequenceNumber
		}

		// Let Pion assemble FU-A fragments and convert NAL units to AVC.
		payload, err := depack.Unmarshal(data)
		if len(payload) == 0 || err != nil {
			return
		}

		// Memory overflow protection. Can happen if we miss a lot of packets with the marker.
		// https://github.com/AlexxIT/go2rtc/issues/675
		if len(buf) > 5*1024*1024 {
			buf = buf[: 0 : 512*1024]
		}

		// Fix TP-Link Tapo TC70: sends SPS and PPS with packet.Marker = true
		// Reolink Duo 2: sends SPS with Marker and PPS without
		if packet.Marker && len(payload) < PSMaxSize {
			switch NALUType(payload) {
			case NALUTypeSPS, NALUTypePPS:
				buf = append(buf, payload...)
				return
			case NALUTypeSEI:
				// RtspServer https://github.com/AlexxIT/go2rtc/issues/244
				// sends, marked SPS, marked PPS, marked SEI, marked IFrame
				return
			}
		}

		if len(buf) == 0 {
			for {
				// Amcrest IP4M-1051: 9, 7, 8, 6, 28...
				// Amcrest IP4M-1051: 9, 6, 1
				switch NALUType(payload) {
				case NALUTypeIFrame:
					// fix IFrame without SPS,PPS
					buf = append(buf, ps...)
				case NALUTypeSEI, NALUTypeAUD:
					// fix ffmpeg with transcoding first frame
					i := annexb.AVCCNALUSize(payload)
					if i == 0 {
						return
					}

					// check if only one NAL (fix ffmpeg transcoding for Reolink RLC-510A)
					if i >= len(payload) {
						return
					}

					payload = payload[i:]
					continue
				case NALUTypePFrame, NALUTypeSPS, NALUTypePPS: // pass
				default:
					return // skip any unknown NAL unit type
				}
				break
			}
		}

		// collect all NALs for Access Unit
		if !packet.Marker {
			buf = append(buf, payload...)
			return
		}

		if len(buf) > 0 {
			payload = append(buf, payload...)
			buf = buf[:0]
		}

		// should not be that huge SPS
		// A long SPS is valid (e.g., High profile with scaling matrices can exceed 128 bytes),
		// so only repair the AU when it is not well-formed AVCC.
		if NALUType(payload) == NALUTypeSPS && binary.BigEndian.Uint32(payload) >= PSMaxSize && !isValidAVCC(payload) {
			// some Chinese buggy cameras have a single packet with SPS+PPS+IFrame separated by 00 00 00 01
			// https://github.com/AlexxIT/WebRTC/issues/391
			// https://github.com/AlexxIT/WebRTC/issues/392
			payload = annexb.FixAnnexBInAVCC(payload)
		}

		//log.Printf("[AVC] %v, len: %d, ts: %10d, seq: %d", NALUTypes(payload), len(payload), packet.Timestamp, packet.SequenceNumber)

		clone := *packet
		clone.Version = RTPPacketVersionAVC
		clone.Payload = payload
		handler(&clone)
	}
}

// isValidAVCC reports whether b is a sequence of non-empty length-prefixed NAL
// units covering b exactly, with forbidden_zero_bit cleared and no Annex B start
// code (00 00 01) inside any NAL unit.
func isValidAVCC(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for len(b) > 0 {
		size := annexb.AVCCNALUSize(b)
		if size <= 4 {
			return false
		}
		nalu := b[4:size]
		if nalu[0]&0x80 != 0 || bytes.Contains(nalu, []byte{0, 0, 1}) {
			return false
		}
		b = b[size:]
	}
	return true
}

func RTPPay(mtu uint16, handler core.HandlerFunc) core.HandlerFunc {
	if mtu == 0 {
		mtu = 1472
	}

	payloader := &Payloader{IsAVC: true}
	sequencer := rtp.NewRandomSequencer()
	mtu -= 12 // rtp.Header size

	return func(packet *rtp.Packet) {
		if packet.Version != RTPPacketVersionAVC {
			handler(packet)
			return
		}

		payloads := payloader.Payload(mtu, packet.Payload)
		last := len(payloads) - 1
		for i, payload := range payloads {
			clone := rtp.Packet{
				Header: rtp.Header{
					Version:        2,
					Marker:         i == last,
					SequenceNumber: sequencer.NextSequenceNumber(),
					Timestamp:      packet.Timestamp,
				},
				Payload: payload,
			}
			handler(&clone)
		}
	}
}
