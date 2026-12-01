package mp4

import (
	"encoding/binary"
	"io"
	"strconv"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/v2/h264"
	"github.com/AlexxIT/go2rtc/pkg/v2/h26x"
	"github.com/AlexxIT/go2rtc/pkg/v2/stream"
	"github.com/pion/rtp"
)

func BenchmarkAVCConfig(b *testing.B) {
	f := loadFixture(b, "high")
	au := f.frames[0].Metadata.(h264.AccessUnit)
	b.ReportAllocs()
	for b.Loop() {
		c, err := h264.NewAVCConfig(au)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := c.MarshalBinary(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDTS(b *testing.B) {
	for _, name := range []string{"baseline", "high", "hrd"} {
		b.Run(name, func(b *testing.B) {
			f := loadFixture(b, name)
			var timing h264.DTS
			var i int
			var offset, end int64
			for _, p := range f.Packets {
				end = max(end, p.PTS)
			}
			emit := func(h264.TimedAccessUnit) error { return nil }
			b.ReportAllocs()
			for b.Loop() {
				if err := timing.Push(f.frames[i].Metadata.(h264.AccessUnit), f.Packets[i].PTS+offset, emit); err != nil {
					b.Fatal(err)
				}
				i++
				if i == len(f.frames) {
					offset += end + 3600
					i = 0
				}
			}
		})
	}
}

func BenchmarkInitialization(b *testing.B) {
	f := loadFixture(b, "high")
	c, err := h264.NewAVCConfig(f.frames[0].Metadata.(h264.AccessUnit))
	if err != nil {
		b.Fatal(err)
	}
	record, err := c.MarshalBinary()
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = initialization("avc1", "avcC", record, c.Format(), h264.ClockRate)
	}
}

var fragmentSink []byte

func BenchmarkFragment(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		fragmentSink = fragment(31, 3600, 100<<10, 1<<24, 10800, -3600)
	}
}

func BenchmarkLargeIDR(b *testing.B) {
	for _, size := range []int{100 << 10, 1 << 20} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			f := loadFixture(b, "baseline")
			frame := f.frames[0]
			au := frame.Metadata.(h264.AccessUnit)
			data := make([]byte, size)
			copy(data, au.AVCC)
			r := h26x.NewAVCC(au.AVCC)
			last, offset := 0, 0
			for nal := r.Next(); nal != nil; nal = r.Next() {
				last, offset = offset, offset+4+len(nal)
			}
			binary.BigEndian.PutUint32(data[last:], uint32(len(data)-last-4))
			au.AVCC, frame.Payload, frame.Metadata = data, data, au
			// The same immutable AU bytes can feed every consumer.
			m, _ := NewMuxer(Options{})
			b.ReportAllocs()
			var ts uint32
			for b.Loop() {
				frame.Timestamp = ts
				if err := m.Push(frame, discardSegment); err != nil {
					b.Fatal(err)
				}
				ts += 3600
			}
		})
	}
}

func BenchmarkRTPToMP4Fanout(b *testing.B) {
	for _, count := range []int{1, 4, 16} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			f := loadFixture(b, "baseline")
			s, _ := h264.NewSource(nil, stream.Limits{MaxBytes: 1 << 20, MaxFrames: 100, MaxDuration: 1 << 20})
			pay, _ := h264.RTPPay(1200, 96, 7)
			muxers, subs := make([]*Muxer, count), make([]*stream.Consumer, count)
			for i := range muxers {
				muxers[i], _ = NewMuxer(Options{})
				subs[i], _ = s.Subscribe(1)
				b.Cleanup(subs[i].Close)
			}
			var packetErr error
			pushPacket := func(packet rtp.Packet) {
				if err := s.Push(&packet); err != nil {
					packetErr = err
				}
			}
			var index int
			var ts uint32
			b.ReportAllocs()
			for b.Loop() {
				au := f.frames[index].Metadata.(h264.AccessUnit)
				au.Timestamp = ts
				if err := pay.Push(au, pushPacket); err != nil || packetErr != nil {
					b.Fatalf("packetization %v, source %v", err, packetErr)
				}
				for i, sub := range subs {
					select {
					case frame := <-sub.Frames():
						if err := muxers[i].Push(frame, discardSegment); err != nil {
							b.Fatal(err)
						}
					default:
						b.Fatal("expected a frame")
					}
				}
				ts += 3600
				index = (index + 1) % len(f.frames)
			}
		})
	}
}

func discardSegment(s Segment) error {
	_, err := s.WriteTo(io.Discard)
	return err
}
