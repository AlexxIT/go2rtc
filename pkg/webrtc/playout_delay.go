package webrtc

import (
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// PlayoutDelayURI is the RTP header extension that tells the receiver how long
// it may buffer video before rendering it.
// https://webrtc.googlesource.com/src/+/main/docs/native-code/rtp-hdrext/playout-delay/README.md
const PlayoutDelayURI = "http://www.webrtc.org/experiments/rtp-hdrext/playout-delay"

// MaxPlayoutDelay, when not nil, is the longest time the receiver may buffer
// video before rendering it. It must be set before NewServerAPI. Nil (the
// default) leaves the receiver's own jitter buffer alone.
//
// Chrome grows its video jitter buffer after a few large keyframes and does
// not shrink it again (about 500 ms for a 720p camera on Wi-Fi). Zero renders
// every frame as soon as it is decoded: a late frame then shows as a short
// stutter instead. Firefox and Safari ignore the extension.
var MaxPlayoutDelay *time.Duration

// playoutDelayStep is the unit of the extension's values.
const playoutDelayStep = 10 * time.Millisecond

func configurePlayoutDelay(m *webrtc.MediaEngine, i *interceptor.Registry) error {
	if MaxPlayoutDelay == nil {
		return nil
	}

	// Marshal checks the range.
	payload, err := rtp.PlayoutDelayExtension{
		MinDelay: 0,
		MaxDelay: uint16(*MaxPlayoutDelay / playoutDelayStep),
	}.Marshal()
	if err != nil {
		return err
	}

	ext := webrtc.RTPHeaderExtensionCapability{URI: PlayoutDelayURI}
	if err = m.RegisterHeaderExtension(ext, webrtc.RTPCodecTypeVideo); err != nil {
		return err
	}
	i.Add(&playoutDelayFactory{payload: payload})
	return nil
}

type playoutDelayFactory struct {
	payload []byte
}

func (f *playoutDelayFactory) NewInterceptor(string) (interceptor.Interceptor, error) {
	return &playoutDelayInterceptor{payload: f.payload}, nil
}

// playoutDelayInterceptor adds the playout delay extension to every packet of
// a local stream, when the remote side negotiated it. Only video streams can
// negotiate it, because the extension is registered for video only.
type playoutDelayInterceptor struct {
	interceptor.NoOp
	payload []byte
}

func (p *playoutDelayInterceptor) BindLocalStream(info *interceptor.StreamInfo, writer interceptor.RTPWriter) interceptor.RTPWriter {
	var id uint8
	for _, ext := range info.RTPHeaderExtensions {
		if ext.URI == PlayoutDelayURI {
			id = uint8(ext.ID)
		}
	}
	if id == 0 {
		return writer
	}

	return interceptor.RTPWriterFunc(func(header *rtp.Header, b []byte, attr interceptor.Attributes) (int, error) {
		// The header may share its Extensions array with other consumers of
		// the same packet: copy it before adding to it.
		h := *header
		h.Extensions = append([]rtp.Extension(nil), header.Extensions...)
		if err := h.SetExtension(id, p.payload); err != nil {
			return writer.Write(header, b, attr)
		}
		return writer.Write(&h, b, attr)
	})
}
