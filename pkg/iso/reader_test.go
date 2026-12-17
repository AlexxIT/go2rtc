package iso

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func testValidationAtom(name string, data []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(8+len(data)))
	b = append(b, name...)
	return append(b, data...)
}

func TestDecodeAtomBounds(t *testing.T) {
	// Invalid or unsupported atom sizes.
	for _, size := range []uint32{0, 1, 2, 3, 4, 5, 6, 7, 9, 0xffffffff} {
		b := testValidationAtom("free", nil)
		binary.BigEndian.PutUint32(b, size)
		if _, err := DecodeAtoms(b); err == nil {
			t.Fatalf("invalid size %d accepted", size)
		}
	}

	// Extended 64-bit atom sizes are not supported.
	b := binary.BigEndian.AppendUint32(nil, 1)
	b = append(b, "free"...)
	b = binary.BigEndian.AppendUint64(b, 16)
	if _, err := DecodeAtoms(b); err == nil {
		t.Fatal("extended atom size accepted")
	}

	// Truncated atom headers.
	for i := 0; i < 8; i++ {
		if _, err := DecodeAtom(make([]byte, i)); err == nil {
			t.Fatalf("short header length %d accepted", i)
		}
	}

	// Atoms with missing mandatory fields.
	for _, name := range []string{"tkhd", "mdhd", "stsd", "avc1", "hev1", "mp4a", "mfhd", "tfhd", "tfdt", "trun"} {
		if _, err := DecodeAtom(testValidationAtom(name, nil)); err == nil {
			t.Fatalf("truncated %s accepted", name)
		}
	}

	// Valid atom with a regular 32-bit size.
	data := []byte{1, 2, 3}
	atoms, err := DecodeAtoms(testValidationAtom("mdat", data))
	if err != nil || len(atoms) != 1 || !bytes.Equal(atoms[0].(*AtomMdat).Data, data) {
		t.Fatalf("invalid mdat: atoms=%v, err=%v", atoms, err)
	}
}

func TestDecodeTrunSampleCount(t *testing.T) {
	b := binary.BigEndian.AppendUint32(nil, TrunSampleDuration|TrunSampleSize)
	b = binary.BigEndian.AppendUint32(b, 0xffffffff)
	if _, err := DecodeAtom(testValidationAtom("trun", b)); err == nil {
		t.Fatal("invalid sample count accepted")
	}

	binary.BigEndian.PutUint32(b[4:], 1)
	b = binary.BigEndian.AppendUint32(b, 1024)
	b = binary.BigEndian.AppendUint32(b, 3)

	atom, err := DecodeAtom(testValidationAtom("trun", b))
	if err != nil {
		t.Fatal(err)
	}

	trun := atom.(*AtomTrun)
	if len(trun.SamplesDuration) != 1 || trun.SamplesDuration[0] != 1024 || len(trun.SamplesSize) != 1 || trun.SamplesSize[0] != 3 {
		t.Fatalf("incorrect trun: %+v", trun)
	}

	// No explicit per-sample fields: the sample count must not cause a loop.
	b = binary.BigEndian.AppendUint32(nil, 0)
	b = binary.BigEndian.AppendUint32(b, 0xffffffff)
	if _, err = DecodeAtom(testValidationAtom("trun", b)); err != nil {
		t.Fatal(err)
	}
}

func TestDecodeAtomNesting(t *testing.T) {
	b := testValidationAtom("free", nil)
	for i := 0; i < 100; i++ {
		b = testValidationAtom("moov", b)
	}
	if _, err := DecodeAtoms(b); err == nil {
		t.Fatal("excessive atom nesting accepted")
	}
}
