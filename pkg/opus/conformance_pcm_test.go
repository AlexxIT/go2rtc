package opus

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Write raw signed 16-bit little-endian PCM, preserving decoder history
// across the entire vector. The reference comparator expects 48 kHz PCM.
func writeOpusTestPCM(r io.Reader, w io.Writer, channels int) (int, error) {
	d, err := NewDecoder(48000, channels)
	if err != nil {
		return 0, err
	}
	var pcm [11520]int16
	for i := 0; ; i++ {
		packet, want, err := readOpusTestPacket(r)
		if err == io.EOF && i > 0 {
			return i, nil
		}
		if err != nil {
			return i, fmt.Errorf("packet %d: %w", i+1, err)
		}
		n, err := d.Decode(pcm[:], packet)
		if err != nil {
			return i, fmt.Errorf("packet %d: %w", i+1, err)
		}
		if d.decoder.finalRange != want {
			return i, fmt.Errorf("packet %d TOC %02x: final range %08x != %08x", i+1, packet[0], d.decoder.finalRange, want)
		}
		if err := binary.Write(w, binary.LittleEndian, pcm[:n]); err != nil {
			return i, fmt.Errorf("packet %d PCM: %w", i+1, err)
		}
	}
}

// The official runner accepts either reference reconstruction. References
// are always stereo; opus_compare handles their downmix for mono output.
func compareOpusTestPCM(run func(...string) ([]byte, error), reference, output string, channels int) (string, error) {
	args := []string{"-r", "48000"}
	if channels == 2 {
		args = append([]string{"-s"}, args...)
	}
	var failures string
	for _, suffix := range []string{".dec", "m.dec"} {
		path := reference + suffix
		result, err := run(append(args, path, output)...)
		if err == nil {
			return fmt.Sprintf("%s: %s", filepath.Base(path), result), nil
		}
		failures += fmt.Sprintf("%s: %v\n%s\n", filepath.Base(path), err, result)
	}
	return "", fmt.Errorf("neither reference passed opus_compare:\n%s", failures)
}

func TestOpusConformancePCM(t *testing.T) {
	dir := os.Getenv("OPUS_TEST_VECTORS")
	if dir == "" {
		t.Skip("set OPUS_TEST_VECTORS to the unpacked Opus test vector directory")
	}
	compare := os.Getenv("OPUS_COMPARE")
	if compare == "" {
		compare = "opus_compare"
	}
	path, err := exec.LookPath(compare)
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) ([]byte, error) {
		return exec.Command(path, args...).CombinedOutput()
	}

	for _, channels := range []int{1, 2} {
		for i := 1; i <= 12; i++ {
			name := fmt.Sprintf("testvector%02d", i)
			t.Run(fmt.Sprintf("%dch/%s", channels, name), func(t *testing.T) {
				base := filepath.Join(dir, name)
				f, err := os.Open(base + ".bit")
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				output := filepath.Join(t.TempDir(), "output.pcm")
				pcm, err := os.Create(output)
				if err != nil {
					t.Fatal(err)
				}
				n, err := writeOpusTestPCM(f, pcm, channels)
				closeErr := pcm.Close()
				if err != nil {
					t.Fatalf("%d packets matched: %v", n, err)
				}
				if closeErr != nil {
					t.Fatal(closeErr)
				}
				result, err := compareOpusTestPCM(run, base, output, channels)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("%d packets matched: %s", n, result)
			})
		}
	}
}

func TestOpusConformancePCMInvalidVectors(t *testing.T) {
	for _, data := range [][]byte{
		nil,
		{0, 0, 0, 1},
		{0, 0, 0, 2, 0, 0, 0, 0, 0xf8},
		{0, 0, 0, 0, 0, 0, 0, 0},
	} {
		var pcm bytes.Buffer
		if n, err := writeOpusTestPCM(bytes.NewReader(data), &pcm, 1); err == nil || n != 0 || pcm.Len() != 0 {
			t.Fatalf("%x: %d packets, %d bytes, %v", data, n, pcm.Len(), err)
		}
	}
}

func TestOpusConformancePCMRunner(t *testing.T) {
	// Use a real libopus fixture with stateful mode transitions. Compare
	// the serialized PCM to direct decoding, including sample count and
	// little-endian layout, in both fixed channel formats.
	for _, seq := range hybridVectors(t) {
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
		for _, channels := range []int{1, 2} {
			d, _ := NewDecoder(48000, channels)
			var want []int16
			var pcm [11520]int16
			for _, v := range seq {
				packet, _ := hex.DecodeString(v.Packet)
				n, err := d.Decode(pcm[:], packet)
				if err != nil {
					t.Fatal(err)
				}
				want = append(want, pcm[:n]...)
			}
			var got bytes.Buffer
			n, err := writeOpusTestPCM(bytes.NewReader(stream.Bytes()), &got, channels)
			if err != nil || n != len(seq) || got.Len() != len(want)*2 {
				t.Fatalf("%dch: %d packets, %d bytes, %v", channels, n, got.Len(), err)
			}
			for i, v := range want {
				if int16(binary.LittleEndian.Uint16(got.Bytes()[i*2:])) != v {
					t.Fatalf("%dch: sample %d differs", channels, i)
				}
			}
			stream.Bytes()[7] ^= 1
			got.Reset()
			n, err = writeOpusTestPCM(bytes.NewReader(stream.Bytes()), &got, channels)
			stream.Bytes()[7] ^= 1
			if err == nil || n != 0 || got.Len() != 0 {
				t.Fatal("range mismatch was accepted", n, err)
			}
			if n, err := writeOpusTestPCM(bytes.NewReader(stream.Bytes()), rejectingPCMWriter{}, channels); err == nil || n != 0 {
				t.Fatal("write error was accepted", n, err)
			}
		}
	}
}

type rejectingPCMWriter struct{}

func (rejectingPCMWriter) Write([]byte) (int, error) { return 0, io.ErrShortWrite }

func TestOpusConformancePCMCompare(t *testing.T) {
	for _, channels := range []int{1, 2} {
		for _, pass := range []int{0, 1, 2} {
			calls := 0
			run := func(args ...string) ([]byte, error) {
				calls++
				ref := "vector.dec"
				if calls == 2 {
					ref = "vectorm.dec"
				}
				want := []string{"-r", "48000", ref, "output.pcm"}
				if channels == 2 {
					want = append([]string{"-s"}, want...)
				}
				if !slices.Equal(args, want) {
					t.Fatalf("args %v != %v", args, want)
				}
				if calls == pass {
					return []byte("quality metric"), nil
				}
				return []byte("reference failed"), fmt.Errorf("exit status 1")
			}
			result, err := compareOpusTestPCM(run, "vector", "output.pcm", channels)
			if pass == 0 {
				if err == nil || calls != 2 || !strings.Contains(err.Error(), "vector.dec:") || !strings.Contains(err.Error(), "vectorm.dec:") {
					t.Fatal(calls, err)
				}
			} else if err != nil || calls != pass || !strings.Contains(result, "quality metric") {
				t.Fatal(calls, result, err)
			}
		}
	}
}
