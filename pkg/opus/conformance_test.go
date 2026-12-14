package opus

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// The RFC 6716 / RFC 8251 .bit format stores a big-endian packet size and
// final range, followed by the complete Opus packet (including TOC).
func readOpusTestPacket(r io.Reader) ([]byte, uint32, error) {
	var header [8]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, 0, err
	}

	size := binary.BigEndian.Uint32(header[:4])
	// Bound allocations when reading a damaged vector file. This limit is
	// for the test files, not a restriction on the public packet decoder.
	if size > 65536 {
		return nil, 0, fmt.Errorf("invalid test packet size %d", size)
	}
	packet := make([]byte, size)
	if _, err := io.ReadFull(r, packet); err != nil {
		return nil, 0, fmt.Errorf("truncated test packet: %w", err)
	}
	return packet, binary.BigEndian.Uint32(header[4:]), nil
}

// Use one Decoder for the entire vector to exercise prediction history,
// redundancy, mode transitions and channel transitions. Stop at the first
// failure: subsequent packets may depend on the missing decoder state.
func checkOpusTestRanges(r io.Reader) (int, error) {
	var d Decoder
	var pcm [11520]int16
	for i := 0; ; i++ {
		packet, want, err := readOpusTestPacket(r)
		if err == io.EOF && i > 0 {
			return i, nil
		}
		if err != nil {
			return i, fmt.Errorf("packet %d: %w", i+1, err)
		}
		if _, _, _, err := d.Decode(pcm[:], packet); err != nil {
			return i, fmt.Errorf("packet %d (%d bytes): %w", i+1, len(packet), err)
		}
		if d.finalRange != want {
			return i, fmt.Errorf("packet %d TOC %02x: final range %08x != %08x", i+1, packet[0], d.finalRange, want)
		}
	}
}

// This checks the entropy decoder against the official vectors. Passing it
// is necessary but not sufficient for PCM conformance with RFC 8251.
func TestOpusConformanceRanges(t *testing.T) {
	dir := os.Getenv("OPUS_TEST_VECTORS")
	if dir == "" {
		t.Skip("set OPUS_TEST_VECTORS to the unpacked Opus test vector directory")
	}
	for i := 1; i <= 12; i++ {
		name := fmt.Sprintf("testvector%02d.bit", i)
		t.Run(name, func(t *testing.T) {
			f, err := os.Open(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			n, err := checkOpusTestRanges(f)
			if err != nil {
				t.Fatalf("%d packets matched: %v", n, err)
			}
			t.Logf("%d packets matched", n)
		})
	}
}

// Exercise the runner without external downloads, using the existing
// libopus-generated fixtures that contain SILK, CELT and Hybrid transitions.
func TestOpusConformanceRangeRunner(t *testing.T) {
	f, err := os.Open("testdata/silk_transitions.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var seqs [][]hybridVector
	if err := json.NewDecoder(z).Decode(&seqs); err != nil {
		t.Fatal(err)
	}
	for _, seq := range seqs {
		var stream bytes.Buffer
		for _, v := range seq {
			packet, err := hex.DecodeString(v.Packet)
			if err != nil {
				t.Fatal(err)
			}
			var header [8]byte
			binary.BigEndian.PutUint32(header[:4], uint32(len(packet)))
			binary.BigEndian.PutUint32(header[4:], v.RNG)
			stream.Write(header[:])
			stream.Write(packet)
		}
		data := stream.Bytes()
		if n, err := checkOpusTestRanges(bytes.NewReader(data)); err != nil || n != len(seq) {
			t.Fatalf("%d/%d packets: %v", n, len(seq), err)
		}

		// A damaged final range or a truncated last packet must not pass.
		data[7] ^= 1
		if n, err := checkOpusTestRanges(bytes.NewReader(data)); err == nil || n != 0 {
			t.Fatalf("range mismatch: %d %v", n, err)
		}
		data[7] ^= 1
		if n, err := checkOpusTestRanges(bytes.NewReader(data[:len(data)-1])); err == nil || n != len(seq)-1 {
			t.Fatalf("truncated packet: %d %v", n, err)
		}
	}
}

func TestOpusConformanceInvalidVectors(t *testing.T) {
	for _, data := range [][]byte{
		nil,
		{0, 0, 0, 1},                         // incomplete header
		{0, 0, 0, 2, 0, 0, 0, 0, 0xf8},       // incomplete payload
		{0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0}, // invalid size
		{0, 0, 0, 0, 0, 0, 0, 0},             // missing packet (PLC)
		{0, 0, 0, 1, 0, 0, 0, 0, 0xf8},       // TOC only (PLC)
	} {
		if n, err := checkOpusTestRanges(bytes.NewReader(data)); err == nil || n != 0 {
			t.Fatalf("%x: %d %v", data, n, err)
		}
	}
}
