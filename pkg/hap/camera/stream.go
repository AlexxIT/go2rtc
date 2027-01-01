package camera

import (
	"errors"
	"fmt"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/hap"
	"github.com/AlexxIT/go2rtc/pkg/srtp"
)

type Stream struct {
	id           string
	client       *hap.Client
	service      *hap.Service
	sessionStore SessionStore
	sessionLock  SessionLock
}

func NewStream(
	client *hap.Client, videoCodec *VideoCodecConfiguration, audioCodec *AudioCodecConfiguration,
	videoSession, audioSession *srtp.Session, bitrate int,
) (*Stream, error) {
	return NewStreamWithState(client, videoCodec, audioCodec, videoSession, audioSession, bitrate, nil)
}

// NewStreamWithState records reservations so a later process can recover them.
// A nil store disables persistent recovery.
func NewStreamWithState(
	client *hap.Client, videoCodec *VideoCodecConfiguration, audioCodec *AudioCodecConfiguration,
	videoSession, audioSession *srtp.Session, bitrate int, store SessionStore,
) (*Stream, error) {
	stream := &Stream{
		id:           core.RandString(16, 0),
		client:       client,
		sessionStore: store,
	}

	if err := stream.GetFreeStream(); err != nil {
		return nil, err
	}

	if err := stream.ExchangeEndpoints(videoSession, audioSession); err != nil {
		_ = stream.Close()
		return nil, err
	}

	if bitrate != 0 {
		bitrate /= 1024 // convert bps to kbps
	} else {
		// I don't know if 1920 is a good value. I'd prefer 4096 because that's
		// the value used by top cameras, like Dahua. However, Logitech cameras
		// do not start with this setting. Users tested the value 1920, but
		// unfortunately did not test 2048.
		// https://github.com/AlexxIT/go2rtc/issues/2425
		bitrate = 1920 // default kbps for general FullHD camera
	}

	videoCodec.RTPParams = []RTPParams{
		{
			PayloadType:  99,
			SSRC:         videoSession.Local.SSRC,
			MaxBitrate:   uint16(bitrate), // iPhone query 299Kbps, iPad/AppleTV query 802Kbps
			RTCPInterval: 0.5,
			MaxMTU:       []uint16{1378},
		},
	}
	audioCodec.RTPParams = []RTPParams{
		{
			PayloadType:  110,
			SSRC:         audioSession.Local.SSRC,
			MaxBitrate:   24, // any iDevice query 24Kbps (this is OK for 16KHz and 1 channel)
			RTCPInterval: 5,

			ComfortNoisePayloadType: []uint8{13},
		},
	}
	audioCodec.ComfortNoise = []byte{0}

	config := &SelectedStreamConfiguration{
		Control: SessionControl{
			SessionID: stream.id,
			Command:   SessionCommandStart,
		},
		VideoCodec: *videoCodec,
		AudioCodec: *audioCodec,
	}

	if err := stream.SetStreamConfig(config); err != nil {
		_ = stream.Close()
		return nil, err
	}

	return stream, nil
}

// GetFreeStream search free streaming service.
// Usual every HomeKit camera can stream only to two clients simultaniosly.
// So it has two similar services for streaming.
func (s *Stream) GetFreeStream() error {
	acc, err := s.client.GetFirstAccessory()
	if err != nil {
		return err
	}

	if s.recoverStaleStreams(acc) {
		if acc, err = s.client.GetFirstAccessory(); err != nil {
			return err
		}
	}

	for _, srv := range acc.Services {
		char := srv.GetCharacter(TypeStreamingStatus)
		if char == nil {
			continue
		}
		var status StreamingStatus
		if err = char.ReadTLV8(&status); err != nil {
			return err
		}
		if status.Status != StreamingStatusAvailable {
			continue
		}
		lock, busy := s.lockSession(srv.IID)
		if busy {
			continue
		}
		if lock != nil {
			// Keep the lock even if persistence fails. Playback can still work,
			// but a competing process must not reclaim this live reservation.
			_ = lock.Save(s.id)
		}
		s.sessionLock = lock
		s.service = srv
		return nil
	}

	return errors.New("hap: no free streams")
}

func (s *Stream) ExchangeEndpoints(videoSession, audioSession *srtp.Session) error {
	req := SetupEndpointsRequest{
		SessionID: s.id,
		Address: Address{
			IPVersion:    0,
			IPAddr:       videoSession.Local.Addr,
			VideoRTPPort: videoSession.Local.Port,
			AudioRTPPort: audioSession.Local.Port,
		},
		VideoCrypto: SRTPCryptoSuite{
			MasterKey:  string(videoSession.Local.MasterKey),
			MasterSalt: string(videoSession.Local.MasterSalt),
		},
		AudioCrypto: SRTPCryptoSuite{
			MasterKey:  string(audioSession.Local.MasterKey),
			MasterSalt: string(audioSession.Local.MasterSalt),
		},
	}

	char := s.service.GetCharacter(TypeSetupEndpoints)
	if err := char.Write(&req); err != nil {
		return err
	}
	if err := s.client.PutCharacters(char); err != nil {
		return err
	}

	var res SetupEndpointsResponse
	if err := s.client.GetCharacter(char); err != nil {
		return err
	}
	if err := char.ReadTLV8(&res); err != nil {
		return err
	}
	if res.Status != 0 || res.SessionID != s.id {
		return fmt.Errorf("hap: setup endpoints rejected (status %d)", res.Status)
	}

	videoSession.Remote = &srtp.Endpoint{
		Addr:       res.Address.IPAddr,
		Port:       res.Address.VideoRTPPort,
		MasterKey:  []byte(res.VideoCrypto.MasterKey),
		MasterSalt: []byte(res.VideoCrypto.MasterSalt),
		SSRC:       res.VideoSSRC,
	}

	audioSession.Remote = &srtp.Endpoint{
		Addr:       res.Address.IPAddr,
		Port:       res.Address.AudioRTPPort,
		MasterKey:  []byte(res.AudioCrypto.MasterKey),
		MasterSalt: []byte(res.AudioCrypto.MasterSalt),
		SSRC:       res.AudioSSRC,
	}

	return nil
}

func (s *Stream) SetStreamConfig(config *SelectedStreamConfiguration) error {
	char := s.service.GetCharacter(TypeSelectedStreamConfiguration)
	if err := char.Write(config); err != nil {
		return err
	}
	if err := s.client.PutCharacters(char); err != nil {
		return err
	}

	return s.client.GetCharacter(char)
}

func (s *Stream) Close() error {
	if s.sessionLock != nil {
		defer s.sessionLock.Close()
		s.sessionLock = nil
	}
	_ = s.client.Conn.SetDeadline(time.Now().Add(hap.ConnDeadline))
	defer s.client.Conn.SetDeadline(time.Time{})
	return s.endSession(s.service, s.id)
}

func (s *Stream) endSession(service *hap.Service, id string) error {
	config := &SelectedStreamConfiguration{
		Control: SessionControl{
			SessionID: id,
			Command:   SessionCommandEnd,
		},
	}

	selected := service.GetCharacter(TypeSelectedStreamConfiguration)
	if selected == nil {
		return errors.New("hap: missing selected stream configuration")
	}
	char := *selected
	if err := char.Write(config); err != nil {
		return err
	}
	return s.client.PutCharacters(&char)
}
