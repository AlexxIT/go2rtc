package mp4

import (
	"encoding/binary"
	"slices"

	"github.com/AlexxIT/go2rtc/pkg/iso"
	"github.com/AlexxIT/go2rtc/pkg/v2/h264"
)

const trackID = 1

func initialization(entry, configBox string, config []byte, f h264.AVCFormat, timescale uint32) []byte {
	m := iso.NewMovie(720 + len(config))
	m.StartAtom("ftyp")
	m.WriteString("iso6")
	m.WriteUint32(0)
	m.WriteString("isomiso6")
	m.EndAtom()

	m.StartAtom(iso.Moov)
	m.WriteMovieHeader()
	m.StartAtom(iso.MoovTrak)
	m.WriteTrackHeader(trackID, f.Width, f.Height)

	m.StartAtom(iso.MoovTrakMdia)
	m.WriteMediaHeader(timescale)
	m.WriteMediaHandler("vide", "VideoHandler")
	m.StartAtom(iso.MoovTrakMdiaMinf)
	m.WriteVideoMediaInfo()
	m.WriteDataInfo()
	m.WriteSampleTable(func() {
		visualSampleEntry(m, entry, configBox, config, f)
	})
	m.EndAtom() // minf
	m.EndAtom() // mdia
	m.EndAtom() // trak

	m.StartAtom(iso.MoovMvex)
	m.WriteTrackExtend(trackID)
	m.EndAtom()
	m.EndAtom() // moov
	return m.Bytes()
}

func visualSampleEntry(m *iso.Movie, entry, configBox string, config []byte, f h264.AVCFormat) {
	m.StartAtom(entry)
	m.Skip(6)
	m.WriteUint16(1) // data_reference_index
	m.Skip(16)
	m.WriteUint16(f.Width)
	m.WriteUint16(f.Height)
	m.WriteUint32(72 << 16)
	m.WriteUint32(72 << 16)
	m.Skip(4)
	m.WriteUint16(1) // frame_count
	m.Skip(32)       // compressorname
	m.WriteUint16(24)
	m.WriteUint16(0xffff)

	m.StartAtom(configBox)
	m.Write(config)
	m.EndAtom()
	if f.SARWidth != 0 && f.SARHeight != 0 && f.SARWidth != f.SARHeight {
		m.StartAtom("pasp")
		m.WriteUint32(uint32(f.SARWidth))
		m.WriteUint32(uint32(f.SARHeight))
		m.EndAtom()
	}
	if f.FullRange || f.ColourPrimaries != 2 || f.TransferCharacteristics != 2 || f.MatrixCoefficients != 2 {
		m.StartAtom("colr")
		m.WriteString("nclx")
		m.WriteUint16(uint16(f.ColourPrimaries))
		m.WriteUint16(uint16(f.TransferCharacteristics))
		m.WriteUint16(uint16(f.MatrixCoefficients))
		var fullRange byte
		if f.FullRange {
			fullRange = 0x80
		}
		m.WriteBytes(fullRange)
		m.EndAtom()
	}
	m.EndAtom()
}

type fragmentLayout struct {
	header                      []byte
	sequence, dts, sample, mdat int
}

var singleSample = makeFragmentLayout()

// ISO/IEC 14496-12:2022 §§8.8.7, 8.8.8, 8.8.12. The data offset
// is relative to moof, and the version 1 trun carries a signed CTS offset.
// One sample per fragment gives a fixed header layout. Build it once with
// the ISO box writer and set the sample-specific fields in an owned copy.
func makeFragmentLayout() fragmentLayout {
	var layout fragmentLayout
	m := iso.NewMovie(112)
	m.StartAtom(iso.Moof)
	m.StartAtom(iso.MoofMfhd)
	m.WriteUint32(0)
	layout.sequence = len(m.Bytes())
	m.WriteUint32(0)
	m.EndAtom()

	m.StartAtom(iso.MoofTraf)
	m.StartAtom(iso.MoofTrafTfhd)
	m.WriteUint32(iso.TfhdDefaultBaseIsMoof)
	m.WriteUint32(trackID)
	m.EndAtom()
	m.StartAtom(iso.MoofTrafTfdt)
	m.WriteUint32(1 << 24)
	layout.dts = len(m.Bytes())
	m.WriteUint64(0)
	m.EndAtom()
	m.StartAtom(iso.MoofTrafTrun)
	m.WriteUint32(1<<24 | iso.TrunDataOffset | iso.TrunSampleDuration | iso.TrunSampleSize | iso.TrunSampleFlags | iso.TrunSampleCTS)
	m.WriteUint32(1)
	offset := len(m.Bytes())
	m.WriteUint32(0)
	layout.sample = len(m.Bytes())
	m.Skip(16) // duration, size, flags, composition offset
	m.EndAtom()
	m.EndAtom() // traf
	m.EndAtom() // moof
	binary.BigEndian.PutUint32(m.Bytes()[offset:], uint32(len(m.Bytes())+8))
	layout.mdat = len(m.Bytes())
	m.WriteUint32(0)
	m.WriteString("mdat")
	layout.header = m.Bytes()
	return layout
}

func fragment(sequence, duration, size, flags uint32, decode uint64, composition int32) []byte {
	b := slices.Clone(singleSample.header)
	binary.BigEndian.PutUint32(b[singleSample.sequence:], sequence)
	binary.BigEndian.PutUint64(b[singleSample.dts:], decode)
	fields := b[singleSample.sample:]
	binary.BigEndian.PutUint32(fields, duration)
	binary.BigEndian.PutUint32(fields[4:], size)
	binary.BigEndian.PutUint32(fields[8:], flags)
	binary.BigEndian.PutUint32(fields[12:], uint32(composition))
	binary.BigEndian.PutUint32(b[singleSample.mdat:], size+8)
	return b
}
