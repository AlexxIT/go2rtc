package magic

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/flv"
	"github.com/AlexxIT/go2rtc/pkg/h264/annexb"
	"github.com/AlexxIT/go2rtc/pkg/magic/bitstream"
	"github.com/AlexxIT/go2rtc/pkg/magic/mjpeg"
	"github.com/AlexxIT/go2rtc/pkg/mpegts"
	"github.com/AlexxIT/go2rtc/pkg/mpjpeg"
	"github.com/AlexxIT/go2rtc/pkg/nut"
	"github.com/AlexxIT/go2rtc/pkg/wav"
	"github.com/AlexxIT/go2rtc/pkg/y4m"
)

// Open selects a producer using buffered lookahead.
// The reader must support at least 4096 bytes of lookahead.
func Open(rd core.PeekReader) (core.Producer, error) {
	return OpenWithBackchannel(rd, nil)
}

// OpenWithBackchannel also detects a reverse audio channel when a writer is
// available. Only producers supporting it implement core.Consumer.
func OpenWithBackchannel(rd core.PeekReader, w io.WriteCloser) (core.Producer, error) {
	b, err := rd.Peek(4)
	if err != nil {
		return nil, err
	}

	switch string(b) {
	case annexb.StartCode:
		return bitstream.Open(rd)
	case wav.FourCC:
		return wav.Open(rd)
	case y4m.FourCC:
		return y4m.Open(rd)
	case nut.Signature:
		if w != nil {
			return nut.OpenBackchannel(rd, w)
		}
		return nut.Open(rd)
	}

	switch string(b[:3]) {
	case flv.Signature:
		return flv.Open(rd)
	}

	switch [2]byte(b) {
	case [2]byte{0xFF, 0xD8}:
		return mjpeg.Open(rd)
	case [2]byte{0xFF, 0xF1}, [2]byte{0xFF, 0xF9}:
		return aac.Open(rd)
	case [2]byte{'-', '-'}:
		return mpjpeg.Open(rd)
	}

	switch b[0] {
	case mpegts.SyncByte:
		return mpegts.Open(rd)
	}

	// support MJPEG with trash on start
	// https://github.com/AlexxIT/go2rtc/issues/747
	if b, err = rd.Peek(4096); err != nil {
		return nil, err
	}

	if i := bytes.Index(b, []byte{0xFF, 0xD8, 0xFF, 0xDB}); i > 0 {
		_, _ = rd.Discard(i)
		return mjpeg.Open(rd)
	}

	return nil, errors.New("magic: unsupported header: " + hex.EncodeToString(b[:4]))
}
