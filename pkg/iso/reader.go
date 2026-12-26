package iso

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	mathbits "math/bits"

	"github.com/AlexxIT/go2rtc/pkg/bits"
)

type Atom struct {
	Name string
	Data []byte
}

type AtomTkhd struct {
	TrackID uint32
}

type AtomMdhd struct {
	TimeScale uint32
}

type AtomVideo struct {
	Name   string
	Config []byte
}

type AtomAudio struct {
	Name       string
	Channels   uint16
	SampleRate uint32
	Config     []byte
}

type AtomMfhd struct {
	Sequence uint32
}

type AtomMdat struct {
	Data []byte
}

type AtomTfhd struct {
	TrackID        uint32
	SampleDuration uint32
	SampleSize     uint32
	SampleFlags    uint32
}

type AtomTfdt struct {
	DecodeTime uint64
}

type AtomTrun struct {
	DataOffset       uint32
	FirstSampleFlags uint32
	SamplesDuration  []uint32
	SamplesSize      []uint32
	SamplesFlags     []uint32
	SamplesCTS       []uint32
}

func DecodeAtom(b []byte) (any, error) {
	return decodeAtom(b, 0)
}

func decodeAtom(b []byte, depth int) (any, error) {
	size, err := atomSize(b)
	if err != nil {
		return nil, err
	}

	return decodeAtomData(string(b[4:8]), b[8:size], depth)
}

// atomSize validates the atom size, including its 8-byte header.
func atomSize(b []byte) (int, error) {
	if len(b) < 8 {
		return 0, io.ErrUnexpectedEOF
	}

	size := binary.BigEndian.Uint32(b)

	// ISO BMFF defines two special sizes:
	// 0 - atom extends to the end of the file
	// 1 - actual size is stored in a 64-bit extended header
	// Neither is supported by this parser.
	if size < 8 {
		return 0, errors.New("iso: invalid atom size")
	}

	// Validate before converting to int to avoid overflow on 32-bit systems.
	if uint64(size) > uint64(len(b)) {
		return 0, io.ErrUnexpectedEOF
	}

	return int(size), nil
}

func decodeAtomData(name string, data []byte, depth int) (any, error) {
	// Limit recursion to prevent stack exhaustion with deeply nested atoms.
	if depth >= 64 {
		return nil, errors.New("iso: atom nesting too deep")
	}

	switch name {
	// useful containers
	case Moov, MoovTrak, MoovTrakMdia, MoovTrakMdiaMinf, MoovTrakMdiaMinfStbl, Moof, MoofTraf:
		return decodeAtoms(data, depth+1)

	case MoovTrakTkhd, MoovTrakMdiaMdhd:
		if len(data) < 16 {
			return nil, io.ErrUnexpectedEOF
		}

		// Version 0 uses 32-bit creation and modification times.
		// Version 1 uses 64-bit times, shifting the following fields.
		offset := 12
		if data[0] == 1 {
			offset = 20
		}

		if len(data) < offset+4 {
			return nil, io.ErrUnexpectedEOF
		}

		value := binary.BigEndian.Uint32(data[offset:])
		if name == MoovTrakTkhd {
			return &AtomTkhd{TrackID: value}, nil
		}
		return &AtomMdhd{TimeScale: value}, nil

	case MoovTrakMdiaMinfStblStsd:
		// FullBox header (4 bytes) and entry count (4 bytes).
		if len(data) < 8 {
			return nil, io.ErrUnexpectedEOF
		}

		// support only 1 codec entry
		if n := binary.BigEndian.Uint32(data[4:]); n == 1 {
			return decodeAtom(data[8:], depth+1)
		}

	case "avc1", "hev1":
		// VisualSampleEntry contains 78 bytes before child atoms.
		const sampleEntrySize = 78
		if len(data) < sampleEntrySize {
			return nil, io.ErrUnexpectedEOF
		}

		atom, err := decodeAtom(data[sampleEntrySize:], depth+1)
		if err != nil {
			return nil, err
		}

		if conf, ok := atom.(*Atom); ok {
			return &AtomVideo{Name: name, Config: conf.Data}, nil
		}

	case "mp4a":
		atom := &AtomAudio{Name: name}

		rd := bits.NewReader(data)
		rd.ReadBytes(6 + 2 + 2 + 2 + 4) // skip
		atom.Channels = rd.ReadUint16()
		rd.ReadBytes(2 + 2 + 2) // skip
		atom.SampleRate = uint32(rd.ReadFloat32())

		// Reject truncated AudioSampleEntry fields before reading child atoms.
		if rd.EOF {
			return nil, io.ErrUnexpectedEOF
		}

		atom2, err := decodeAtom(rd.Left(), depth+1)
		if err != nil {
			return nil, err
		}

		if conf, ok := atom2.(*Atom); ok {
			_, b, _ := bytes.Cut(conf.Data, []byte{5, 0x80, 0x80, 0x80})
			if n := len(b); n > 0 && n > 1+int(b[0]) {
				atom.Config = b[1 : 1+b[0]]
			}
		}

		return atom, nil

	case MoofMfhd:
		// FullBox header (4 bytes) and sequence number (4 bytes).
		if len(data) < 8 {
			return nil, io.ErrUnexpectedEOF
		}

		return &AtomMfhd{Sequence: binary.BigEndian.Uint32(data[4:])}, nil

	case MoofTrafTfhd:
		rd := bits.NewReader(data)
		_ = rd.ReadUint8() // version
		flags := rd.ReadUint24()

		atom := &AtomTfhd{
			TrackID: rd.ReadUint32(),
		}

		// Optional fields preceding the default sample parameters.
		if flags&1 != 0 { // base-data-offset-present
			rd.ReadBytes(8)
		}
		if flags&2 != 0 { // sample-description-index-present
			rd.ReadBytes(4)
		}

		if flags&TfhdDefaultSampleDuration != 0 {
			atom.SampleDuration = rd.ReadUint32()
		}
		if flags&TfhdDefaultSampleSize != 0 {
			atom.SampleSize = rd.ReadUint32()
		}
		if flags&TfhdDefaultSampleFlags != 0 {
			atom.SampleFlags = rd.ReadUint32()
		}

		// The flags may reference fields missing from the atom.
		if rd.EOF {
			return nil, io.ErrUnexpectedEOF
		}

		return atom, nil

	case MoofTrafTfdt:
		// Version 0 uses a 32-bit decode time, version 1 uses 64 bits.
		if len(data) < 8 {
			return nil, io.ErrUnexpectedEOF
		}

		if data[0] == 0 {
			return &AtomTfdt{DecodeTime: uint64(binary.BigEndian.Uint32(data[4:]))}, nil
		}

		if len(data) < 12 {
			return nil, io.ErrUnexpectedEOF
		}

		return &AtomTfdt{DecodeTime: binary.BigEndian.Uint64(data[4:])}, nil

	case MoofTrafTrun:
		rd := bits.NewReader(data)
		_ = rd.ReadUint8() // version
		flags := rd.ReadUint24()
		samples := rd.ReadUint32()

		atom := &AtomTrun{}

		if flags&TrunDataOffset != 0 {
			atom.DataOffset = rd.ReadUint32()
		}
		if flags&TrunFirstSampleFlags != 0 {
			atom.FirstSampleFlags = rd.ReadUint32()
		}

		if rd.EOF {
			return nil, io.ErrUnexpectedEOF
		}

		// Each enabled per-sample field occupies 4 bytes.
		fields := flags & (TrunSampleDuration | TrunSampleSize | TrunSampleFlags | TrunSampleCTS)
		sampleSize := 4 * mathbits.OnesCount32(fields)

		// No per-sample fields: defaults are stored elsewhere.
		// Avoid looping over a potentially huge sample count.
		if sampleSize == 0 {
			return atom, nil
		}

		// Validate the sample count before reading or allocating sample data.
		// Use division to avoid overflow when calculating the total size.
		if uint64(samples) > uint64(len(rd.Left())/sampleSize) {
			return nil, io.ErrUnexpectedEOF
		}

		for range samples {
			if flags&TrunSampleDuration != 0 {
				atom.SamplesDuration = append(atom.SamplesDuration, rd.ReadUint32())
			}
			if flags&TrunSampleSize != 0 {
				atom.SamplesSize = append(atom.SamplesSize, rd.ReadUint32())
			}
			if flags&TrunSampleFlags != 0 {
				atom.SamplesFlags = append(atom.SamplesFlags, rd.ReadUint32())
			}
			if flags&TrunSampleCTS != 0 {
				atom.SamplesCTS = append(atom.SamplesCTS, rd.ReadUint32())
			}
		}

		return atom, nil

	case Mdat:
		return &AtomMdat{Data: data}, nil
	}

	return &Atom{Name: name, Data: data}, nil
}

func DecodeAtoms(b []byte) ([]any, error) {
	return decodeAtoms(b, 0)
}

func decodeAtoms(b []byte, depth int) (atoms []any, err error) {
	for len(b) > 0 {
		size, err := atomSize(b)
		if err != nil {
			return nil, err
		}

		atom, err := decodeAtomData(string(b[4:8]), b[8:size], depth)
		if err != nil {
			return nil, err
		}

		if childs, ok := atom.([]any); ok {
			atoms = append(atoms, childs...)
		} else {
			atoms = append(atoms, atom)
		}

		b = b[size:]
	}

	return atoms, nil
}
