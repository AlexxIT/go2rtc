package nut

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestMuxerRoundTrip(t *testing.T) {
	streams := []Stream{
		{Class: classAudio, Tag: "ALAW", TimeBase: TimeBase{1, 8000}, SampleRate: 8000, Channels: 1},
		{Class: classVideo, Tag: "I420", TimeBase: TimeBase{1, 90000}, Width: 320, Height: 240},
		{Class: classAudio, Tag: "\xff\x00", TimeBase: TimeBase{1, 8000}, SampleRate: 8000, Channels: 1, Extra: []byte{0x15, 0x88}},
	}
	frames := []Frame{
		{StreamID: 0, Key: true, Data: bytes.Repeat([]byte{0xd5}, 160)},
		{StreamID: 1, Key: true, Data: make([]byte, 320*240*3/2)},
		{StreamID: 2, Key: true, Data: []byte{1, 2, 3}},
		{StreamID: 0, PTS: 160, Key: true, Data: []byte{1, 2}},
		{StreamID: 1, PTS: 3600, Data: make([]byte, 320*240*3/2)},
		{StreamID: 0, PTS: 1 << 32, Key: true, Data: []byte{3, 4}},
	}

	var b bytes.Buffer
	m, err := NewMuxer(&b, streams)
	if err != nil {
		t.Fatal(err)
	}

	for _, frame := range frames {
		if err = m.WriteFrame(frame); err != nil {
			t.Fatal(err)
		}
	}

	d, err := NewDemuxer(&b)
	if err != nil {
		t.Fatal(err)
	}

	if len(d.Streams) != len(streams) {
		t.Fatal("wrong stream count")
	}

	for i, want := range streams {
		got := d.Streams[i]

		// The reader adds private timestamp state to each stream.
		got.shift, got.maxPTSDistance, got.lastPTS = 0, 0, 0
		if !bytes.Equal(got.Extra, want.Extra) {
			t.Fatalf("stream %d: codec configuration mismatch", i)
		}

		got.Extra, want.Extra = nil, nil

		if !reflect.DeepEqual(got, want) {
			t.Fatalf("stream %d: got %+v, want %+v", i, got, want)
		}
	}

	for i, want := range frames {
		got, err := d.ReadFrame()
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}

		if !reflect.DeepEqual(got, want) {
			t.Fatalf("frame %d: payload or metadata mismatch", i)
		}
	}

	if _, err = d.ReadFrame(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF, got %v", err)
	}
}

type muxShortWriter struct{}

func (muxShortWriter) Write(b []byte) (int, error) {
	return len(b) - 1, nil
}

func TestMuxerShortWrite(t *testing.T) {
	s := Stream{
		Class:      classAudio,
		Tag:        "ALAW",
		TimeBase:   TimeBase{1, 8000},
		SampleRate: 8000,
		Channels:   1,
	}
	if _, err := NewMuxer(muxShortWriter{}, []Stream{s}); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("expected short write, got %v", err)
	}
}

func TestMuxerInvalidStream(t *testing.T) {
	var b bytes.Buffer
	valid := Stream{
		Class:      classAudio,
		Tag:        "ALAW",
		TimeBase:   TimeBase{1, 8000},
		SampleRate: 8000,
		Channels:   1,
	}
	if _, err := NewMuxer(&b, []Stream{valid, {}}); !errors.Is(err, errInvalid) {
		t.Fatalf("expected invalid stream, got %v", err)
	}

	// Never leave partial headers behind when a later stream is invalid.
	if b.Len() != 0 {
		t.Fatal("wrote headers for an invalid stream")
	}
}

// A failure after the headers have been sent must be terminal, even if the
// writer would accept more data on the next call.
type muxFailWriter struct {
	bytes.Buffer
	err   error
	calls int
}

func (w *muxFailWriter) Write(b []byte) (int, error) {
	w.calls++
	if w.err != nil {
		return 0, w.err
	}
	return w.Buffer.Write(b)
}

func TestMuxerWriteError(t *testing.T) {
	w := &muxFailWriter{}
	s := Stream{
		Class:      classAudio,
		Tag:        "ALAW",
		TimeBase:   TimeBase{1, 8000},
		SampleRate: 8000,
		Channels:   1,
	}
	m, err := NewMuxer(w, []Stream{s})
	if err != nil {
		t.Fatal(err)
	}
	frame := Frame{Key: true, Data: []byte{1}}

	// Invalid arguments are not transport failures and must not poison m.
	if err = m.WriteFrame(Frame{StreamID: 1}); !errors.Is(err, errInvalid) {
		t.Fatalf("expected invalid frame, got %v", err)
	}
	if err = m.WriteFrame(frame); err != nil {
		t.Fatal(err)
	}

	w.err = io.ErrClosedPipe
	if err = m.WriteFrame(frame); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("expected closed pipe, got %v", err)
	}

	calls := w.calls
	w.err = nil
	if err = m.WriteFrame(frame); !errors.Is(err, io.ErrClosedPipe) || w.calls != calls {
		t.Fatalf("write after failure: err=%v, calls=%d", err, w.calls-calls)
	}
}

func TestMuxerLargeHeader(t *testing.T) {
	// A forward pointer larger than 4096 bytes has its own CRC, in addition
	// to the body CRC. Exercise both using the existing reader.
	s := Stream{
		Class:    classVideo,
		Tag:      "H264",
		TimeBase: TimeBase{1, 90000},
		Width:    320,
		Height:   240,
		Extra:    bytes.Repeat([]byte{1, 2}, 3000),
	}

	var b bytes.Buffer
	if _, err := NewMuxer(&b, []Stream{s}); err != nil {
		t.Fatal(err)
	}

	d, err := NewDemuxer(&b)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(d.Streams[0].Extra, s.Extra) {
		t.Fatal("codec configuration mismatch")
	}
}

func BenchmarkMuxerWriteFrame(b *testing.B) {
	for _, tt := range []struct {
		name string
		size int
	}{
		{"audio", 160},
		{"video", 128 * 1024}, // Forces a syncpoint on every frame.
	} {
		b.Run(tt.name, func(b *testing.B) {
			s := Stream{
				Class:      classAudio,
				Tag:        "ALAW",
				TimeBase:   TimeBase{1, 8000},
				SampleRate: 8000,
				Channels:   1,
			}
			if tt.name == "video" {
				s = Stream{
					Class:    classVideo,
					Tag:      "H264",
					TimeBase: TimeBase{1, 90000},
					Width:    1920,
					Height:   1080,
				}
			}

			m, err := NewMuxer(io.Discard, []Stream{s})
			if err != nil {
				b.Fatal(err)
			}
			frame := Frame{Data: make([]byte, tt.size), Key: true}

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				frame.PTS = int64(i) * 160
				if err := m.WriteFrame(frame); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// TestMuxerFFmpeg uses FFmpeg as an independent reader of our NUT output.
// This is opt-in because it requires FFmpeg with libx264, libx265 and libopus.
// Run with GO2RTC_TEST_FFMPEG=1 go test ./pkg/nut -run TestMuxerFFmpeg -v.
func TestMuxerFFmpeg(t *testing.T) {
	if os.Getenv("GO2RTC_TEST_FFMPEG") != "1" {
		t.Skip("set GO2RTC_TEST_FFMPEG=1 to run FFmpeg tests")
	}

	const (
		audio = "-f lavfi -i anullsrc=r=16000:cl=mono "
		video = "-f lavfi -i testsrc2=size=128x96:rate=10 "
		h264  = "-c:v libx264 -preset ultrafast -tune zerolatency -threads:v 1"
		hevc  = "-c:v libx265 -preset ultrafast -x265-params pools=1:frame-threads=1:log-level=error"
	)

	for _, tt := range []struct {
		name string
		in   string
		out  string
		want []string
	}{
		{"PCMA to Opus", audio + "-c:a pcm_alaw", "-c:a libopus", []string{core.CodecOpus}},
		{"PCM to AAC", audio + "-c:a pcm_s16le", "-c:a aac", []string{core.CodecAAC}},
		{"G722 to PCMA", audio + "-c:a g722", "-c:a pcm_alaw", []string{core.CodecPCMA}},
		{"H264 copy", video + h264, "-c:v copy", []string{core.CodecH264}},
		{"H265 to H264", video + hevc, h264, []string{core.CodecH264}},
		{"RAW to H264", video + "-c:v rawvideo -pix_fmt yuv420p -threads:v 1", h264, []string{core.CodecH264}},
		{"H264 and AAC", video + audio + h264 + " -c:a aac", "-c:v copy -c:a libopus", []string{core.CodecH264, core.CodecOpus}},
		{"H264 B-frames copy", video + "-c:v libx264 -threads:v 1 -bf 2", "-c:v copy", []string{core.CodecH264}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Use real encoded packets and extradata, not synthetic payloads.
			input := runMuxerFFmpeg(t, nil, tt.in+" -t 0.8 -f nut -write_index 0 pipe:1")
			d, err := NewDemuxer(bytes.NewReader(input))
			if err != nil {
				t.Fatal(err)
			}

			var b bytes.Buffer
			m, err := NewMuxer(&b, d.Streams)
			if err != nil {
				t.Fatal(err)
			}

			for {
				f, err := d.ReadFrame()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if err = m.WriteFrame(f); err != nil {
					t.Fatal(err)
				}
			}

			// The input must work on a non-seekable pipe, and the result must
			// contain decodable media rather than just valid NUT headers.
			output := runMuxerFFmpeg(t, b.Bytes(), "-f nut -i pipe:0 -map 0 "+tt.out+" -f nut -write_index 0 pipe:1")
			runMuxerFFmpeg(t, output, "-f nut -i pipe:0 -map 0 -f null -")

			d, err = NewDemuxer(bytes.NewReader(output))
			if err != nil {
				t.Fatal(err)
			}
			if len(d.Streams) != len(tt.want) {
				t.Fatalf("streams = %d, want %d", len(d.Streams), len(tt.want))
			}
			for i, s := range d.Streams {
				codec, _ := streamCodec(s)
				if codec == nil || codec.Name != tt.want[i] {
					t.Fatalf("stream %d: codec = %v, want %s", i, codec, tt.want[i])
				}
			}

			frames := make([]int, len(d.Streams))
			for {
				f, err := d.ReadFrame()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if len(f.Data) != 0 && !f.EOR {
					frames[f.StreamID]++
				}
			}
			for i, n := range frames {
				if n == 0 {
					t.Fatalf("stream %d: no frames", i)
				}
			}
		})
	}
}

func runMuxerFFmpeg(t *testing.T, input []byte, args string) []byte {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "ffmpeg", append([]string{"-hide_banner", "-v", "error", "-xerror", "-nostdin"}, strings.Fields(args)...)...)
	cmd.Stdin = bytes.NewReader(input)

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	b, err := cmd.Output()
	if err != nil {
		t.Fatalf("ffmpeg %s: %v\n%s", args, err, stderr.String())
	}

	return b
}
