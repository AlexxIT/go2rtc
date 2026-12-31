package webrtc

import (
	"encoding/binary"
	"io"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

const (
	testFrameTime = 40 * time.Millisecond // 25 fps
	noLoss        = -1
)

// videoPacketWriter keeps the time of each outgoing packet by frame, the RTP
// timestamp is the number of the frame.
type videoPacketWriter struct{ frames map[uint32][]time.Time }

func (w *videoPacketWriter) WriteRTP(header *rtp.Header, payload []byte) (int, error) {
	w.frames[header.Timestamp] = append(w.frames[header.Timestamp], time.Now())
	return len(payload), nil
}

func (*videoPacketWriter) Write(b []byte) (int, error) { return len(b), nil }

// sendFrames passes H.264 frames of these sizes through AddTrack at 25 fps and
// returns when the packets of each frame left, counted from its arrival. The
// viewer loses a burst right before the frame lossAt. It runs in a synctest
// bubble, so the time is exact.
func sendFrames(t *testing.T, lossAt int, sizes []int) [][]time.Duration {
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()

	local := NewTrack(core.KindVideo)
	wr := &videoPacketWriter{frames: map[uint32][]time.Time{}}
	local.writer = wr
	tr, err := pc.AddTransceiverFromTrack(local, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	if err != nil {
		t.Fatal(err)
	}
	if err = tr.SetMid("0"); err != nil {
		t.Fatal(err)
	}

	codec := &core.Codec{Name: core.CodecH264, ClockRate: 90000, PayloadType: 96}
	media := &core.Media{ID: "0", Kind: core.KindVideo, Direction: core.DirectionSendonly, Codecs: []*core.Codec{codec}}
	source := &core.Codec{Name: core.CodecH264, ClockRate: 90000, PayloadType: core.PayloadTypeRAW}
	track := core.NewReceiver(&core.Media{Kind: core.KindVideo, Direction: core.DirectionRecvonly}, source)

	conn := &Conn{pc: pc, Mode: core.ModeActiveProducer}
	if err = conn.AddTrack(media, codec, track); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	for i, size := range sizes {
		if i == lossAt {
			local.lossy.Store(true)
		}
		avcc := binary.BigEndian.AppendUint32(nil, uint32(size))
		avcc = append(avcc, 0x65) // IDR
		avcc = append(avcc, make([]byte, size-1)...)
		track.Input(&rtp.Packet{Header: rtp.Header{Timestamp: uint32(i)}, Payload: avcc})
		time.Sleep(testFrameTime)
	}

	sender := conn.Senders[0]
	sender.Close()
	sender.Wait()

	frames := make([][]time.Duration, len(sizes))
	for i := range frames {
		arrival := start.Add(time.Duration(i) * testFrameTime)
		for _, sent := range wr.frames[uint32(i)] {
			frames[i] = append(frames[i], sent.Sub(arrival))
		}
		if len(frames[i]) == 0 {
			t.Fatalf("frame %d is lost", i)
		}
	}
	return frames
}

func TestPaceVideo(t *testing.T) {
	// a second of small frames, then a keyframe
	sizes := append(slices.Repeat([]int{15_000}, 25), 240_000)

	synctest.Test(t, func(t *testing.T) {
		frames := sendFrames(t, 0, sizes)

		for i, frame := range frames[:25] {
			if last := frame[len(frame)-1]; last != 0 {
				t.Errorf("small frame %d: the last packet left after %s", i, last)
			}
		}

		// 240 000 bytes at 40 Mbit/s take 48 ms, less the burst of 3.3 ms
		keyframe := frames[25]
		if last := keyframe[len(keyframe)-1]; last < 44*time.Millisecond || last > 48*time.Millisecond {
			t.Errorf("keyframe: the last packet left after %s", last)
		}

		burst := map[time.Duration]int{}
		for _, sent := range keyframe {
			burst[sent]++
			if burst[sent] > 14 {
				t.Fatalf("keyframe: more than 14 packets back to back after %s", sent)
			}
		}
	})
}

// A viewer who loses nothing gets each frame at once.
func TestPaceVideoWithoutLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for i, frame := range sendFrames(t, noLoss, []int{15_000, 1_000_000, 15_000}) {
			if last := frame[len(frame)-1]; last != 0 {
				t.Errorf("frame %d: the last packet left after %s", i, last)
			}
		}
	})
}

// A source faster than the minimum rate must not be held back or lose frames.
func TestPaceVideoFastSource(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// 5 seconds at 100 Mbit/s
		frames := sendFrames(t, 0, slices.Repeat([]int{500_000}, 5*25))

		// from the third second on, each frame leaves before the next arrives
		for i, frame := range frames[2*25:] {
			if last := frame[len(frame)-1]; last > testFrameTime {
				t.Fatalf("frame %d: the last packet left after %s", 2*25+i, last)
			}
		}
	})
}

// The bitrate is known before the loss, so a fast source is not held back even
// right after it.
func TestPaceVideoFastSourceLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// 3 seconds at 100 Mbit/s, the loss is after the second one
		for i, frame := range sendFrames(t, 2*25, slices.Repeat([]int{500_000}, 3*25)) {
			if last := frame[len(frame)-1]; last > testFrameTime {
				t.Fatalf("frame %d: the last packet left after %s", i, last)
			}
		}
	})
}

// TestReadRTCPNack - a request for a burst of packets marks the track as lossy,
// a request for a few does not
func TestReadRTCPNack(t *testing.T) {
	tests := []struct {
		name  string
		nacks []rtcp.NackPair
		lossy bool
	}{
		{"one packet", []rtcp.NackPair{{PacketID: 7}}, false},
		{"two separate packets", []rtcp.NackPair{{PacketID: 7}, {PacketID: 107}}, false},
		{"four packets", []rtcp.NackPair{{PacketID: 7, LostPackets: 0b111}}, false},
		{"five packets", []rtcp.NackPair{{PacketID: 7, LostPackets: 0b1111}}, true},
		{"five packets in two pairs", []rtcp.NackPair{{PacketID: 7, LostPackets: 0b11}, {PacketID: 107, LostPackets: 0b1}}, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			nack, err := rtcp.Marshal([]rtcp.Packet{
				&rtcp.TransportLayerNack{SenderSSRC: 1, MediaSSRC: 1, Nacks: test.nacks},
			})
			if err != nil {
				t.Fatal(err)
			}

			packets := [][]byte{nack}
			read := func(b []byte, a interceptor.Attributes, _ interceptor.RTCPReader) (int, interceptor.Attributes, error) {
				if len(packets) == 0 {
					return 0, nil, io.EOF
				}
				n := copy(b, packets[0])
				packets = packets[1:]
				return n, a, nil
			}

			track := NewTrack(core.KindVideo)
			sender, _ := newRTCPSender(t, track, rtcpScript(read))
			readRTCP(sender)
			if lossy := track.lossy.Load(); lossy != test.lossy {
				t.Fatalf("lossy is %t", lossy)
			}
		})
	}
}
