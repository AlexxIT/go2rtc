package miss

import (
	"encoding/binary"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/xiaomi/crypto"
	"github.com/pion/rtp"
)

// testConn returns prepared media packets, then io.EOF.
type testConn struct {
	Conn
	packets [][2][]byte
}

func (c *testConn) SetDeadline(time.Time) error { return nil }
func (c *testConn) Close() error                { return nil }

func (c *testConn) ReadPacket() (hdr, payload []byte, err error) {
	if len(c.packets) == 0 {
		return nil, nil, io.EOF
	}
	pkt := c.packets[0]
	c.packets = c.packets[1:]
	return pkt[0], pkt[1], nil
}

func TestProducerKeepsProbedPackets(t *testing.T) {
	const (
		h265Slice    = "\x00\x00\x00\x01\x02\x01slice"
		h265Keyframe = "\x00\x00\x00\x01\x40\x01vps\x00\x00\x00\x01\x42\x01sps\x00\x00\x00\x01\x44\x01pps\x00\x00\x00\x01\x26\x01idr"
		h264Slice    = "\x00\x00\x00\x01\x41slice"
		h264Keyframe = "\x00\x00\x00\x01\x67\x42\x00\x1fsps\x00\x00\x00\x01\x68pps\x00\x00\x00\x01\x65idr"
	)

	type packet struct {
		codecID uint32
		payload string
	}

	tests := []struct {
		name    string
		audio   bool
		packets []packet
		video   []uint16 // expected sequence numbers
		sound   []uint16
	}{{
		name:  "H265 waits for audio",
		audio: true,
		packets: []packet{
			{codecH265, h265Slice}, // depends on a frame that we never had
			{codecH265, h265Keyframe},
			{codecH265, h265Slice},
			{codecOPUS, "opus"},
			{codecH265, h265Slice},
			{codecOPUS, "opus"},
		},
		video: []uint16{1, 2, 4},
		sound: []uint16{3, 5},
	}, {
		name:  "H265 after audio",
		audio: true,
		packets: []packet{
			{codecOPUS, "opus"},
			{codecH265, h265Keyframe},
			{codecH265, h265Slice},
			{codecOPUS, "opus"},
		},
		video: []uint16{1, 2},
		sound: []uint16{3},
	}, {
		name: "H264 without audio",
		packets: []packet{
			{codecH264, h264Slice},
			{codecH264, h264Keyframe},
			{codecH264, h264Slice},
		},
		video: []uint16{1, 2},
	}}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			key := make([]byte, 32)
			conn := &testConn{}
			for i, pkt := range test.packets {
				hdr := make([]byte, hdrSize)
				binary.LittleEndian.PutUint32(hdr[4:], pkt.codecID)
				binary.LittleEndian.PutUint32(hdr[8:], uint32(i))
				payload, err := crypto.Encode([]byte(pkt.payload), key)
				if err != nil {
					t.Fatal(err)
				}
				conn.packets = append(conn.packets, [2][]byte{hdr, payload})
			}

			client := &Client{Conn: conn, key: key}
			medias, probed, err := probe(client, test.audio)
			if err != nil {
				t.Fatal(err)
			}

			got := map[string][]uint16{}
			prod := &Producer{Connection: core.Connection{Medias: medias}, client: client, probed: probed}
			for _, media := range medias {
				if media.Direction != core.DirectionRecvonly {
					continue
				}
				track, err := prod.GetTrack(media, media.Codecs[0])
				if err != nil {
					t.Fatal(err)
				}
				track.Input = func(packet *rtp.Packet) {
					got[media.Kind] = append(got[media.Kind], packet.SequenceNumber)
				}
			}

			if err = prod.Start(); err == nil {
				t.Fatal("Start must return the read error")
			}
			if !slices.Equal(got[core.KindVideo], test.video) {
				t.Errorf("video = %v, want %v", got[core.KindVideo], test.video)
			}
			if !slices.Equal(got[core.KindAudio], test.sound) {
				t.Errorf("audio = %v, want %v", got[core.KindAudio], test.sound)
			}
		})
	}
}
