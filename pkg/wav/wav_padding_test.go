package wav

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strconv"
	"testing"
)

func TestReadHeaderSkipsChunkPadding(t *testing.T) {
	wav := func(chunks ...[]byte) []byte {
		b := []byte("RIFF\x00\x00\x00\x00WAVE")
		for _, c := range chunks {
			b = append(b, c...)
		}
		binary.LittleEndian.PutUint32(b[4:], uint32(len(b)-8))
		return b
	}
	chunk := func(id string, data []byte) []byte {
		b := binary.LittleEndian.AppendUint32([]byte(id), uint32(len(data)))
		b = append(b, data...)
		if len(data)%2 == 1 {
			b = append(b, 0)
		}
		return b
	}

	fmtData := []byte{
		1, 0, // PCM
		1, 0, // mono
		0x40, 0x1f, 0, 0, // 8000 Hz
		0x80, 0x3e, 0, 0, // 16000 bytes per second
		2, 0, // block align
		16, 0, // bits per sample
	}
	audio := []byte{1, 2, 3, 4}

	for _, size := range []int{0, 1, 2, 3, 7} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			custom := chunk("JUNK", make([]byte, size))
			oddFmt := append(append([]byte{}, fmtData...), make([]byte, size%2)...)
			for _, input := range [][]byte{
				wav(chunk("fmt ", fmtData), custom, chunk("data", audio)),
				wav(custom, chunk("fmt ", oddFmt), chunk("data", audio)),
			} {
				r := bytes.NewReader(input)
				codec, err := ReadHeader(r)
				if err != nil {
					t.Fatal(err)
				}
				if codec.ClockRate != 8000 || codec.Channels != 1 {
					t.Fatalf("unexpected codec: %v", codec)
				}
				rest, err := io.ReadAll(r)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(rest, audio) {
					t.Fatalf("audio = %v, want %v", rest, audio)
				}
			}
		})
	}

	t.Run("missing padding", func(t *testing.T) {
		input := wav(chunk("fmt ", fmtData), []byte("JUNK\x01\x00\x00\x00x"))
		if _, err := ReadHeader(bytes.NewReader(input)); !errors.Is(err, io.EOF) {
			t.Fatalf("error = %v, want EOF", err)
		}
	})
}
