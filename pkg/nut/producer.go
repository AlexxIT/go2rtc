package nut

import (
	"errors"
	"io"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

// Producer connects a sequential NUT demuxer to the media graph.
type Producer struct {
	core.Connection

	demuxer *Demuxer
	tracks  []track
	mu      sync.Mutex
}

// track holds the codec and conversion state for one NUT stream ID.
// Unsupported streams occupy empty slots to preserve direct indexing.
type track struct {
	codec      *core.Codec
	receiver   atomic.Pointer[core.Receiver]
	rawSize    int
	scale      timestampScale
	seq        uint16
	lengthSize uint8 // 0 for Annex B; otherwise NAL length field size
}

// Open initializes a streaming NUT producer from the container headers.
// Only supported codecs are advertised, but the track table preserves
// original stream IDs for direct frame dispatch.
func Open(r io.Reader) (*Producer, error) {
	prod, err := openProducer(r)
	if err != nil {
		return nil, err
	}
	if len(prod.Medias) == 0 {
		return nil, errors.New("nut: no supported streams")
	}
	return prod, nil
}

func openProducer(r io.Reader) (*Producer, error) {
	demuxer, err := NewDemuxer(r)
	if err != nil {
		return nil, err
	}

	prod := &Producer{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "nut",
			Transport:  r,
		},
		demuxer: demuxer,
		tracks:  make([]track, len(demuxer.Streams)),
	}

	// Medias contains only supported streams, whereas tracks uses the
	// original container indices, even if some streams are skipped.
	for i, stream := range demuxer.Streams {
		codec, lengthSize := streamCodec(stream)
		if codec == nil {
			continue
		}

		track := &prod.tracks[i]
		track.codec = codec
		// The clock conversion ratio is invariant for the lifetime of a track.
		track.scale = stream.TimeBase.timestampScale(codec.ClockRate)
		track.lengthSize = lengthSize
		if codec.Name == core.CodecRAW {
			track.rawSize = rawSize(stream)
		}

		media := &core.Media{
			ID:        strconv.Itoa(i),
			Kind:      codec.Kind(),
			Direction: core.DirectionRecvonly,
			Codecs:    []*core.Codec{codec},
		}
		prod.Medias = append(prod.Medias, media)
	}

	return prod, nil
}

// GetTrack attaches a receiver to the requested NUT track. Codec
// pointer identity distinguishes separate streams with identical formats.
// Registration is serialized; Start observes the receiver atomically.
func (c *Producer) GetTrack(media *core.Media, codec *core.Codec) (*core.Receiver, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for i := range c.tracks {
		track := &c.tracks[i]
		if track.codec == nil || track.codec != codec {
			continue
		}

		receiver, err := c.Connection.GetTrack(media, codec)
		if err != nil {
			return nil, err
		}

		// Publish the receiver to the frame loop without taking its mutex
		// for every media packet.
		track.receiver.Store(receiver)
		return receiver, nil
	}

	return nil, core.ErrCantGetTrack
}

// Start reads and dispatches frames until the input ends or an error
// occurs. Unsubscribed streams are still demuxed to maintain container
// state, but their payloads do not enter the codec-specific conversion path.
func (c *Producer) Start() error {
	for {
		frame, err := c.demuxer.ReadFrame()
		if err != nil {
			return err
		}

		c.Recv += len(frame.Data)

		// Stream IDs are validated by the demuxer; lookup needs no search.
		track := &c.tracks[frame.StreamID]
		receiver := track.receiver.Load()
		// End-of-relevance markers and empty frames are not media payloads.
		if receiver == nil || frame.EOR || len(frame.Data) == 0 {
			continue
		}

		ts := track.scale.timestamp(frame.PTS)

		if err = track.writeFrame(receiver, frame.Data, ts); err != nil {
			return err
		}
	}
}

// writeFrame adapts a complete NUT payload to the representation expected
// by the downstream codec handlers. Video framing and PCM/G.722 splitting
// are handled here rather than in the container demuxer.
func (t *track) writeFrame(receiver *core.Receiver, data []byte, ts uint32) error {
	switch t.codec.Name {
	case core.CodecH264, core.CodecH265:
		data = videoPayload(data, t.lengthSize, t.codec.Name == core.CodecH265)
		if len(data) == 0 {
			return errInvalid
		}
	case core.CodecAAC:
		// FFmpeg may preserve ADTS headers when copying AAC from cameras.
		// Noticed at Reolink RLC-520A.
		if aac.IsADTS(data) && int(aac.ReadADTSSize(data)) == len(data) {
			if n := aac.ADTSHeaderLen(data); n < len(data) {
				data = data[n:]
			}
		}
	case core.CodecRAW:
		// A planar raw frame must match the advertised dimensions and
		// subsampling exactly; there is no internal frame header.
		if len(data) != t.rawSize {
			return errInvalid
		}
	case core.CodecPCMA, core.CodecPCMU, core.CodecPCM, core.CodecPCML, core.CodecG722:
		return t.writeAudio(receiver, data, ts)
	}

	t.writePacket(receiver, data, ts)
	return nil
}

// writePacket wraps a payload in the internal RTP packet representation
// with a per-track sequence number and timestamp. Raw payload codecs are
// packetized for the actual transport by downstream consumers.
func (t *track) writePacket(receiver *core.Receiver, data []byte, ts uint32) {
	// Raw payloads use version zero so RTP payloaders do not skip them.
	var version uint8
	if t.codec.IsRTP() {
		version = 2
	}

	packet := &rtp.Packet{
		Header: rtp.Header{
			Version:        version,
			Marker:         true,
			PayloadType:    t.codec.PayloadType,
			SequenceNumber: t.seq,
			Timestamp:      ts,
		},
		Payload: data,
	}

	t.seq++
	receiver.WriteRTP(packet)
}

// writeAudio splits PCM and G.722 data on sample boundaries. A NUT audio
// frame may contain much more than an RTP payload, so each output chunk
// is limited to 20 ms and 1200 bytes, with a matching timestamp increment.
func (t *track) writeAudio(receiver *core.Receiver, data []byte, ts uint32) error {
	// Bytes per RTP timestamp tick: one byte per channel for G.711,
	// two for 16-bit PCM. G.722 contributes one coded byte per 8 kHz tick.
	step := max(int(t.codec.Channels), 1)

	switch t.codec.Name {
	case core.CodecPCM, core.CodecPCML:
		step *= 2
	case core.CodecG722:
		step = 1
	}

	if len(data)%step != 0 {
		return errInvalid
	}

	// Bound the number of whole sample steps before converting to bytes
	// so the payload limit never splits an interleaved audio sample.
	size := min(int(t.codec.ClockRate)/50, 1200/step) * step
	if size == 0 {
		return errInvalid
	}

	for len(data) > 0 {
		n := min(len(data), size)
		// Limit capacity to this packet so downstream append cannot
		// overwrite the bytes belonging to the next packet.
		t.writePacket(receiver, data[:n:n], ts)

		ts += uint32(n / step)
		data = data[n:]
	}

	return nil
}
