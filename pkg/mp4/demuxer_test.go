package mp4

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/iso"
)

func testDemuxAtom(name string, data []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(8+len(data)))
	b = append(b, name...)
	return append(b, data...)
}

func TestDemuxFragmentBounds(t *testing.T) {
	d := &Demuxer{timeScales: map[uint32]float32{1: 1}}
	tfhd := testDemuxAtom("tfhd", []byte{0, 0, 0, 0, 0, 0, 0, 1})
	mdat := testDemuxAtom("mdat", []byte{1, 2, 3})
	trun := func(flags, size uint32) []byte {
		b := binary.BigEndian.AppendUint32(nil, flags)
		b = binary.BigEndian.AppendUint32(b, 1)
		b = binary.BigEndian.AppendUint32(b, 1024)
		if flags&iso.TrunSampleSize != 0 {
			b = binary.BigEndian.AppendUint32(b, size)
		}
		return testDemuxAtom("trun", b)
	}
	flags := uint32(iso.TrunSampleDuration | iso.TrunSampleSize)
	for _, b := range [][]byte{
		bytes.Join([][]byte{tfhd, mdat}, nil),
		bytes.Join([][]byte{tfhd, trun(iso.TrunSampleDuration, 0), mdat}, nil),
		bytes.Join([][]byte{tfhd, trun(flags, 4), mdat}, nil),
		bytes.Join([][]byte{tfhd, trun(flags, 3)}, nil),
	} {
		if id, packets := d.Demux(b); id != 0 || packets != nil {
			t.Fatal("invalid fragment accepted")
		}
	}
	id, packets := d.Demux(bytes.Join([][]byte{tfhd, trun(flags, 3), mdat}, nil))
	if id != 1 || len(packets) != 1 || !bytes.Equal(packets[0].Payload, []byte{1, 2, 3}) {
		t.Fatalf("valid fragment rejected: id=%d, packets=%v", id, packets)
	}
}
