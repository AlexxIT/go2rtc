package mjpeg

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"

	"github.com/pion/rtp"
)

func jpegRTPPacket(offset uint32, timestamp uint32, marker bool, data []byte) *rtp.Packet {
	payload := []byte{0, byte(offset >> 16), byte(offset >> 8), byte(offset), 1, 255, 80, 60}
	if offset == 0 {
		lqt, cqt := MakeTables(50)
		payload = append(payload, 0, 0, 0, 128)
		payload = append(payload, lqt...)
		payload = append(payload, cqt...)
	}
	return &rtp.Packet{
		Header:  rtp.Header{Timestamp: timestamp, Marker: marker},
		Payload: append(payload, data...),
	}
}

func TestRTPDepayJoinMidFrame(t *testing.T) {
	// A short tail used to panic; a long fragment could be mistaken for tables.
	for _, n := range []int{70, 1400} {
		var frames [][]byte
		depay := RTPDepay(func(packet *rtp.Packet) {
			frames = append(frames, bytes.Clone(packet.Payload))
		})

		depay(jpegRTPPacket(14836, 1, true, make([]byte, n)))
		if len(frames) != 0 {
			t.Fatal("emitted an incomplete frame")
		}

		// The next complete frame must be reconstructed without stale data.
		depay(jpegRTPPacket(0, 2, false, []byte{0x12, 0x34}))
		depay(jpegRTPPacket(2, 2, true, []byte{0x56}))

		lqt, cqt := MakeTables(50)
		want := append(MakeHeaders(nil, 1, 640, 480, lqt, cqt), 0x12, 0x34, 0x56, 0xFF, 0xD9)
		if len(frames) != 1 || !bytes.Equal(frames[0], want) {
			t.Fatal("failed to recover at the next frame")
		}
	}
}

func TestRTPDepayMalformedHeader(t *testing.T) {
	for _, payload := range [][]byte{
		nil,
		make([]byte, 7),
		{0, 0, 0, 0, 64, 50, 80, 60},
		{0, 0, 0, 0, 1, 255, 80, 60},
	} {
		n := 0
		depay := RTPDepay(func(*rtp.Packet) { n++ })
		depay(jpegRTPPacket(0, 1, false, []byte{1}))
		// A malformed packet must invalidate the frame already in progress.
		depay(&rtp.Packet{Header: rtp.Header{Timestamp: 1}, Payload: payload})
		depay(jpegRTPPacket(1, 1, true, []byte{2}))
		if n != 0 {
			t.Fatal("emitted a malformed frame")
		}
		depay(jpegRTPPacket(0, 2, true, []byte{3}))
		if n != 1 {
			t.Fatal("failed to recover after malformed packet")
		}
	}
}

func TestRTPDepayNewFrame(t *testing.T) {
	var frame []byte
	depay := RTPDepay(func(packet *rtp.Packet) { frame = bytes.Clone(packet.Payload) })
	// The first frame never receives its marker packet.
	depay(jpegRTPPacket(0, 1, false, []byte{1}))
	depay(jpegRTPPacket(0, 2, true, []byte{2}))

	lqt, cqt := MakeTables(50)
	want := append(MakeHeaders(nil, 1, 640, 480, lqt, cqt), 2, 0xFF, 0xD9)
	if !bytes.Equal(frame, want) {
		t.Fatal("new frame contains data from the incomplete frame")
	}
}

func TestRTPDepayFragmentValidation(t *testing.T) {
	for _, tt := range []struct {
		name      string
		offset    uint32
		timestamp uint32
	}{
		{"missing", 4, 1},
		{"overlap", 1, 1},
		{"different_timestamp", 2, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			n := 0
			depay := RTPDepay(func(*rtp.Packet) { n++ })
			depay(jpegRTPPacket(0, 1, false, []byte{1, 2}))
			depay(jpegRTPPacket(tt.offset, tt.timestamp, true, []byte{3}))
			if n != 0 {
				t.Fatal("emitted an invalid frame")
			}
			depay(jpegRTPPacket(0, 3, true, []byte{4}))
			if n != 1 {
				t.Fatal("failed to recover at the next frame")
			}
		})
	}
}

func TestRTPDepayQuantizationHeader(t *testing.T) {
	for _, header := range [][]byte{
		{0, 1, 0, 128}, // unsupported 16-bit precision
		{0, 0, 0, 0},   // cached tables are not supported
		{0, 0, 0, 64},  // unsupported table count
		{0, 0, 1, 0},   // declared length exceeds payload
	} {
		n := 0
		depay := RTPDepay(func(*rtp.Packet) { n++ })
		packet := jpegRTPPacket(0, 1, true, []byte{1})
		copy(packet.Payload[8:12], header)
		depay(packet)
		if n != 0 {
			t.Fatal("emitted a frame with unsupported quantization tables")
		}
		depay(jpegRTPPacket(0, 2, true, []byte{2}))
		if n != 1 {
			t.Fatal("failed to recover at the next frame")
		}
	}
}

func makeJPEG(t *testing.T, w, h int) []byte {
	t.Helper()

	img := image.NewYCbCr(
		image.Rect(0, 0, w, h),
		image.YCbCrSubsampleRatio420,
	)

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type transcodeCase struct {
	name         string
	w, h         int
	wantW, wantH int
}

func TestTranscode(t *testing.T) {
	// Use small images and thin strips for the size limits. The same crop
	// paths are exercised without processing millions of pixels under -race.
	testTranscode(t, []transcodeCase{
		{"standard", 16, 16, 16, 16},
		{"unaligned_width_1", 17, 16, 17, 16},
		{"unaligned_width_2", 18, 16, 18, 16},
		{"unaligned_width_3", 19, 16, 19, 16},
		{"unaligned_height", 16, 17, 16, 17},
		{"unaligned_both", 17, 19, 17, 19},
		{"small", 3, 5, 3, 5},
		{"max_width", 2040, 16, 2040, 16},
		{"max_height", 16, 2040, 16, 2040},
		{"over_max_width", 2041, 16, 2040, 16},
		{"over_max_height", 16, 2041, 16, 2040},
		{"large", 2560, 16, 2040, 16},
	})
}

func testTranscode(t *testing.T, tests []transcodeCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := makeJPEG(t, tt.w, tt.h)

			b, err := Transcode(b)
			if err != nil {
				t.Fatal(err)
			}

			img, err := jpeg.Decode(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			if want, got := image.Pt(tt.wantW, tt.wantH), img.Bounds().Size(); got != want {
				t.Fatalf("img.Bounds().Size() = %v, want %v", got, want)
			}
		})
	}
}

func TestTranscodeInvalid(t *testing.T) {
	for _, b := range [][]byte{
		nil,
		{},
		{0xFF},
		{0xFF, 0xD8},
	} {
		_, err := Transcode(b)
		if err == nil {
			t.Fatal("expected an error")
		}
	}
}

type rtpPayCase struct {
	name         string
	w, h         int
	wantW, wantH uint8
}

func TestRTPPay(t *testing.T) {
	testRTPPay(t, []rtpPayCase{
		{"standard", 16, 16, 2, 2},
		{"unaligned_width", 23, 16, 2, 2},
		{"unaligned_height", 16, 23, 2, 2},
		{"unaligned_both", 23, 23, 2, 2},
		{"next_block", 24, 24, 3, 3},
		{"max_width", 2040, 16, 255, 2},
		{"max_height", 16, 2040, 2, 255},
		{"large_width", 2560, 16, 255, 2},
		{"large_height", 16, 2560, 2, 255},
	})
}

func testRTPPay(t *testing.T, tests []rtpPayCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := 0

			handler := RTPPay(func(packet *rtp.Packet) {
				if got := len(packet.Payload); got < 8 {
					t.Fatalf("len(packet.Payload) = %v, want >= %v", got, 8)
				}
				if want, got := tt.wantW, packet.Payload[6]; got != want {
					t.Fatalf("packet.Payload[6] = %v, want %v", got, want)
				}
				if want, got := tt.wantH, packet.Payload[7]; got != want {
					t.Fatalf("packet.Payload[7] = %v, want %v", got, want)
				}
				n++
			})

			handler(&rtp.Packet{
				Payload: makeJPEG(t, tt.w, tt.h),
			})

			if got := n; got <= 0 {
				t.Fatalf("n = %v, want > %v", got, 0)
			}
		})
	}
}

func TestRTPDepaySize(t *testing.T) {
	for _, tt := range []struct {
		w, h         uint8
		wantW, wantH int
	}{
		{80, 60, 640, 480},
		{255, 255, 2040, 2040},
		{64, 240, 2560, 1920},
		{64, 180, 2560, 1440},
		{224, 14, 3840, 2160},
		{32, 162, 2304, 1296},
	} {
		var payload []byte

		handler := RTPDepay(func(packet *rtp.Packet) {
			payload = bytes.Clone(packet.Payload)
		})

		handler(&rtp.Packet{
			Header: rtp.Header{Marker: true},
			Payload: []byte{
				0, 0, 0, 0,
				1, 50, tt.w, tt.h,
			},
		})

		if got := len(payload); got == 0 {
			t.Fatalf("len(payload) = %v, want nonzero, not %v", got, 0)
		}

		conf, err := jpeg.DecodeConfig(bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		if want, got := tt.wantW, conf.Width; got != want {
			t.Fatalf("conf.Width = %v, want %v", got, want)
		}
		if want, got := tt.wantH, conf.Height; got != want {
			t.Fatalf("conf.Height = %v, want %v", got, want)
		}
	}
}

func TestRTPDepayEOI(t *testing.T) {
	for _, tt := range []struct {
		name string
		data []byte
		want []byte
	}{
		{
			"present",
			[]byte{0xFF, 0xD9},
			[]byte{0xFF, 0xD9},
		},
		{
			"missing",
			[]byte{0x12, 0x34},
			[]byte{0x12, 0x34, 0xFF, 0xD9},
		},
		{
			"partial_ff",
			[]byte{0xFF, 0x00},
			[]byte{0xFF, 0x00, 0xFF, 0xD9},
		},
		{
			"partial_d9",
			[]byte{0x12, 0xD9},
			[]byte{0x12, 0xD9, 0xFF, 0xD9},
		},
		{
			"single_byte",
			[]byte{0x12},
			[]byte{0x12, 0xFF, 0xD9},
		},
		{
			"empty",
			nil,
			[]byte{0xFF, 0xD9},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var payload []byte

			handler := RTPDepay(func(packet *rtp.Packet) {
				payload = bytes.Clone(packet.Payload)
			})

			handler(&rtp.Packet{
				Header: rtp.Header{Marker: true},
				Payload: append(
					[]byte{0, 0, 0, 0, 1, 50, 80, 60},
					tt.data...,
				),
			})

			lqt, cqt := MakeTables(50)
			want := MakeHeaders(nil, 1, 640, 480, lqt, cqt)
			want = append(want, tt.want...)

			if got := payload; !bytes.Equal(got, want) {
				t.Fatalf("payload = %x, want %x", got, want)
			}
		})
	}
}
