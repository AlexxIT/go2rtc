package tapo

import (
	"errors"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/mpegts"
)

// Speaker owns a separate, short-lived talk session. Closing it never closes preview.
type Speaker struct {
	client    *Client
	mux       *mpegts.Muxer
	pid       uint16
	timestamp uint32
}

func OpenSpeaker(source string) (*Speaker, error) {
	client, err := Dial(source)
	if err != nil {
		return nil, err
	}
	speaker, err := startSpeaker(client)
	if err != nil {
		_ = client.Close()
	}
	return speaker, err
}

func startSpeaker(client *Client) (*Speaker, error) {
	_ = client.conn1.SetDeadline(time.Now().Add(3 * time.Second))
	if err := client.SetupBackchannel(); err != nil {
		return nil, err
	}
	if client.session2 == "" {
		return nil, errors.New("tapo: missing talk session")
	}
	mux := mpegts.NewMuxer()
	s := &Speaker{client: client, mux: mux, pid: mux.AddTrack(mpegts.StreamTypePCMATapo, 8000)}
	if err := client.WriteBackchannel(mux.GetHeader()); err != nil {
		return nil, err
	}
	return s, nil
}

// WritePCMA accepts mono A-law samples at 8 kHz, with one byte per sample.
func (s *Speaker) WritePCMA(samples []byte) error {
	_ = s.client.conn2.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
	payload := s.mux.GetPayload(s.pid, s.timestamp, samples)
	s.timestamp += uint32(len(samples))
	return s.client.WriteBackchannel(payload)
}

func (s *Speaker) Close() error { return s.client.Close() }
