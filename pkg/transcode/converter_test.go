package transcode

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestBytes(t *testing.T) {
	tests := []struct {
		name   string
		src    core.Codec
		dst    core.Codec
		source string
		expect string
	}{
		{
			name:   "s16be->s16be",
			src:    core.Codec{Name: core.CodecPCM, ClockRate: 8000, Channels: 1},
			dst:    core.Codec{Name: core.CodecPCM, ClockRate: 8000, Channels: 1},
			source: "FCCA00130343062808130B510D9E0F7610DA111113EA15BD16F2168215D41561",
			expect: "FCCA00130343062808130B510D9E0F7610DA111113EA15BD16F2168215D41561",
		},
		{
			name:   "s16be->s16le",
			src:    core.Codec{Name: core.CodecPCM, ClockRate: 8000, Channels: 1},
			dst:    core.Codec{Name: core.CodecPCML, ClockRate: 8000, Channels: 1},
			source: "FCCA00130343062808130B510D9E0F7610DA111113EA15BD16F2168215D41561",
			expect: "CAFC1300430328061308510B9E0D760FDA101111EA13BD15F2168216D4156115",
		},
		{
			name:   "s16be->mulaw",
			src:    core.Codec{Name: core.CodecPCM, ClockRate: 8000, Channels: 1},
			dst:    core.Codec{Name: core.CodecPCMU, ClockRate: 8000, Channels: 1},
			source: "FCCA00130343062808130B510D9E0F7610DA111113EA15BD16F2168215D41561",
			expect: "52FDD1C5BEB8B3B0AEAEABA9A8A8A9AA",
		},
		{
			name:   "s16be->alaw",
			src:    core.Codec{Name: core.CodecPCM, ClockRate: 8000, Channels: 1},
			dst:    core.Codec{Name: core.CodecPCMA, ClockRate: 8000, Channels: 1},
			source: "FCCA00130343062808130B510D9E0F7610DA111113EA15BD16F2168215D41561",
			expect: "7CD4FFED95939E9B8584868083838080",
		},
		{
			name:   "2ch->1ch",
			src:    core.Codec{Name: core.CodecPCM, ClockRate: 8000, Channels: 2},
			dst:    core.Codec{Name: core.CodecPCM, ClockRate: 8000, Channels: 1},
			source: "FCCAFCCA001300130343034306280628081308130B510B510D9E0D9E0F760F76",
			expect: "FCCA00130343062808130B510D9E0F76",
		},
		{
			name:   "1ch->2ch",
			src:    core.Codec{Name: core.CodecPCM, ClockRate: 8000, Channels: 1},
			dst:    core.Codec{Name: core.CodecPCM, ClockRate: 8000, Channels: 2},
			source: "FCCA00130343062808130B510D9E0F76",
			expect: "FCCAFCCA001300130343034306280628081308130B510B510D9E0D9E0F760F76",
		},
		{
			name:   "16khz->8khz",
			src:    core.Codec{Name: core.CodecPCM, ClockRate: 16000, Channels: 1},
			dst:    core.Codec{Name: core.CodecPCM, ClockRate: 8000, Channels: 1},
			source: "FCCAFCCA001300130343034306280628081308130B510B510D9E0D9E0F760F76",
			expect: "FCCA00130343062808130B510D9E0F76",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := Bytes(&test.dst, &test.src)
			b, _ := hex.DecodeString(test.source)
			b = f(b)
			s := fmt.Sprintf("%X", b)
			if want, got := test.expect, s; got != want {
				t.Fatalf("s = %q, want %q", got, want)
			}
		})
	}
}

func TestIncompletePCM(t *testing.T) {
	src := []byte{1, 2, 3}
	for _, name := range []string{core.CodecPCM, core.CodecPCML} {
		codec := &core.Codec{Name: name, ClockRate: 8000}
		if got := Bytes(codec, codec)(src); !bytes.Equal(got, src[:2]) {
			t.Fatalf("%s: %x", name, got)
		}
	}
}

func TestG722Transcode(t *testing.T) {
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile("../g722/testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	wide := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	linear := &core.Codec{Name: core.CodecPCML, ClockRate: 16000}
	encoded, decoded, input := read("encoded.g722"), read("decoded.pcm"), read("input.pcm")
	if got := Bytes(linear, wide)(encoded); !bytes.Equal(got, decoded) {
		t.Fatal("G.722 decode differs from FFmpeg")
	}
	if got := Bytes(wide, linear)(input); !bytes.Equal(got, encoded) {
		t.Fatal("G.722 encode differs from FFmpeg")
	}
	f := Bytes(wide, linear)
	var got []byte
	for i := 0; i < len(input); i += 4 {
		got = append(got, f(input[i:i+4])...)
	}
	if !bytes.Equal(got, encoded) {
		t.Fatal("chunked PCM input changed encoded stream")
	}
	if got := Bytes(wide, wide)(encoded); !bytes.Equal(got, encoded) {
		t.Fatal("G.722 passthrough changed data")
	}
	for _, name := range []string{core.CodecPCMA, core.CodecPCMU} {
		narrow := &core.Codec{Name: name, ClockRate: 8000}
		if got := Bytes(narrow, wide)(encoded[:160]); len(got) != 160 {
			t.Fatalf("%s: %d bytes", name, len(got))
		}
		if got := Bytes(wide, narrow)(make([]byte, 160)); len(got) != 160 {
			t.Fatalf("%s to G.722: %d bytes", name, len(got))
		}
	}
}

func TestG722OddSamples(t *testing.T) {
	src := &core.Codec{Name: core.CodecPCM, ClockRate: 16000}
	dst := &core.Codec{Name: core.CodecG722, ClockRate: 8000}
	input := make([]byte, 64)
	for i := range len(input) / 2 {
		binary.BigEndian.PutUint16(input[2*i:], uint16(i*1237))
	}
	want := Bytes(dst, src)(input)

	convert := Bytes(dst, src)
	var got []byte
	for i := 0; i < len(input); i += 2 {
		got = append(got, convert(input[i:i+2])...)
		if len(got) != (i+2)/4 {
			t.Fatal("wrong number of encoded sample pairs")
		}
		if len(convert(nil)) != 0 {
			t.Fatal("empty input produced output")
		}
	}
	if !bytes.Equal(got, want) {
		t.Fatal("chunked PCM input changed encoded stream")
	}
}

func TestStereo(t *testing.T) {
	src := &core.Codec{Name: core.CodecPCM, ClockRate: 16000, Channels: 2}
	dst := &core.Codec{Name: core.CodecPCML, ClockRate: 16000, Channels: 2}
	input := []byte{0x12, 0x34, 0x80, 0x00, 0xab, 0xcd, 0x7f, 0xff}
	want := []byte{0x34, 0x12, 0x00, 0x80, 0xcd, 0xab, 0xff, 0x7f}
	if got := Bytes(dst, src)(input); !bytes.Equal(got, want) {
		t.Fatalf("stereo: %x, want %x", got, want)
	}
	if got := Bytes(src, dst)(want); !bytes.Equal(got, input) {
		t.Fatalf("reverse stereo: %x, want %x", got, input)
	}
}

func TestBytesUnsupportedFormat(t *testing.T) {
	valid := &core.Codec{Name: core.CodecPCML, ClockRate: 96000, Channels: 2}
	for _, invalid := range []*core.Codec{
		nil,
		{Name: core.CodecPCML, ClockRate: 48000, Channels: 3},
		{Name: core.CodecPCML, ClockRate: 96001},
		{Name: core.CodecPCML, ClockRate: 7349},
		{Name: core.CodecPCML, ClockRate: 1},
		{Name: core.CodecPCML},
		{Name: core.CodecG722, ClockRate: 16000},
		{Name: core.CodecG722, ClockRate: 8000, Channels: 2},
		{Name: core.CodecOpus, ClockRate: 48000},
	} {
		if Bytes(valid, invalid) != nil || Bytes(invalid, valid) != nil || Bytes(invalid, invalid) != nil {
			t.Fatalf("unsupported format accepted: %v", invalid)
		}
	}
	if Bytes(valid, valid) == nil {
		t.Fatal("96 kHz stereo rejected")
	}
}

func TestBytesIncompleteStereoFrame(t *testing.T) {
	for _, name := range []string{core.CodecPCM, core.CodecPCML, core.CodecPCMA, core.CodecPCMU} {
		src := &core.Codec{Name: name, ClockRate: 48000, Channels: 2}
		width := 1
		if name == core.CodecPCM || name == core.CodecPCML {
			width = 2
		}
		input := []byte{1, 2, 3, 4, 5, 6, 7}
		frame := input[:2*width]
		for _, channels := range []uint8{1, 2} {
			for _, rate := range []uint32{48000, 96000, 24000} {
				dst := &core.Codec{Name: core.CodecPCM, ClockRate: rate, Channels: channels}
				f, ref := Bytes(dst, src), Bytes(dst, src)
				if got, want := f(input[:3*width]), ref(frame); !bytes.Equal(got, want) {
					t.Fatalf("%s to %s: incomplete input frame: %x, want %x", src, dst, got, want)
				}
				if got, want := f(frame), ref(frame); !bytes.Equal(got, want) {
					t.Fatalf("%s to %s: incomplete frame affected next packet: %x, want %x", src, dst, got, want)
				}
			}
		}
	}
}

// Generate valid access units and reference PCM using the standalone codec.
func testAACFrames(t *testing.T, rate uint32, channels int) (*core.Codec, [][]byte, [][]byte) {
	t.Helper()
	enc, err := aac.NewEncoder(rate, channels, int(rate)*2*channels)
	if err != nil {
		t.Fatal(err)
	}
	conf := enc.Config()
	dec, err := aac.NewDecoder(conf)
	if err != nil {
		t.Fatal(err)
	}
	var units, linear [][]byte
	samples := make([]int16, aac.AUTime*channels)
	for frame := range 3 {
		for i := range samples {
			samples[i] = int16((i*97+frame*313)%16384 - 8192)
		}
		unit, err := enc.Encode(nil, samples)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := dec.Decode(nil, unit)
		if err != nil || len(decoded) != len(samples) {
			t.Fatalf("decoded samples=%d: %v", len(decoded), err)
		}
		b := make([]byte, len(decoded)*2)
		for i, v := range decoded {
			binary.BigEndian.PutUint16(b[i*2:], uint16(v))
		}
		units = append(units, unit)
		linear = append(linear, b)
	}
	return aac.ConfigToCodec(conf), units, linear
}

func TestAACDecode(t *testing.T) {
	for _, rate := range []uint32{7350, 8000, 11025, 12000, 16000, 22050, 24000, 32000, 44100, 48000, 64000, 88200, 96000} {
		for _, channels := range []int{1, 2} {
			src, units, linear := testAACFrames(t, rate, channels)
			reference := &core.Codec{Name: core.CodecPCM, ClockRate: rate, Channels: uint8(channels)}
			for _, dst := range []*core.Codec{
				{Name: core.CodecPCM, ClockRate: rate, Channels: uint8(channels)},
				{Name: core.CodecPCML, ClockRate: 48000, Channels: 2},
				{Name: core.CodecPCMA, ClockRate: 8000},
				{Name: core.CodecPCMU, ClockRate: 8000},
				{Name: core.CodecG722, ClockRate: 8000},
			} {
				got, want := Bytes(dst, src), Bytes(dst, reference)
				if got == nil || !CanTranscode(dst, src) || !CanTranscode(src, dst) {
					t.Fatalf("unexpected conversion capability: %s to %s", src, dst)
				}
				for i, unit := range units {
					if b := got([]byte{0xff}); len(b) != 0 {
						t.Fatal("invalid access unit produced output")
					}
					if b, ref := got(unit), want(linear[i]); !bytes.Equal(b, ref) {
						t.Fatalf("%s to %s, frame %d: different output", src, dst, i)
					}
				}
			}
		}
	}
}
