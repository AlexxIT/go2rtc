package aac

import (
	"bytes"
	"io"
	"os"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

// testdata:
//   - eld_16k_480.loas: eld-enc --loas (FDK AAC), 1.92 s of a 1 kHz tone
//   - lc_16k.loas: ffmpeg -c:a aac -f latm, 1 s of a 1 kHz tone

func readLOAS(t *testing.T, name string) (*LOASProducer, [][]byte) {
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if !IsLOAS(b) {
		t.Fatal("invalid sync")
	}

	prod, err := OpenLOAS(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}

	units := [][]byte{prod.pending}
	for {
		unit, err := prod.readFrame()
		if err == io.EOF {
			return prod, units
		}
		if err != nil {
			t.Fatal(err)
		}
		units = append(units, unit)
	}
}

func TestLOASELD(t *testing.T) {
	prod, units := readLOAS(t, "eld_16k_480.loas")

	codec := prod.GetMedias()[0].Codecs[0]
	if codec.Name != core.CodecELD {
		t.Fatal("unexpected codec.Name")
	}
	if codec.ClockRate != uint32(16000) {
		t.Fatal("unexpected codec.ClockRate")
	}
	if codec.Channels != uint8(1) {
		t.Fatal("unexpected codec.Channels")
	}
	// AAC-ELD, 16 kHz, mono, 480 samples: the config FDK AAC itself reports
	if codec.FmtpLine != FMTP+"f8f03000" {
		t.Fatal("unexpected codec.FmtpLine")
	}

	// 1.92 s / 30 ms, plus the encoder's delay
	if len(units) < 64 {
		t.Fatal("too few access units")
	}
	for _, unit := range units {
		if len(unit) == 0 {
			t.Fatal("empty access unit")
		}
	}
}

func TestLOASLC(t *testing.T) {
	prod, units := readLOAS(t, "lc_16k.loas")

	codec := prod.GetMedias()[0].Codecs[0]
	if codec.Name != core.CodecAAC {
		t.Fatal("unexpected codec.Name")
	}
	if codec.ClockRate != uint32(16000) {
		t.Fatal("unexpected codec.ClockRate")
	}
	if len(units) < 15 {
		t.Fatal("too few access units")
	}
}

func TestLOASWrongSync(t *testing.T) {
	_, err := OpenLOAS(bytes.NewReader([]byte{0xFF, 0xF1, 0x00, 0x00}))
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestLOASTruncatedFrame(t *testing.T) {
	// The format registry probes the first byte. The reader must still
	// check the remaining sync bits and the declared frame length.
	for _, data := range [][]byte{
		{0x56},
		{0x56, 0xE0},
		{0x56, 0x00, 0x01, 0x00},
		{0x56, 0xE0, 0x04, 0x80},
	} {
		if _, err := OpenLOAS(bytes.NewReader(data)); err == nil {
			t.Errorf("accepted incomplete or invalid frame %x", data)
		}
	}
}
