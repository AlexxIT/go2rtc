package nest

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/webrtc"
	"github.com/pion/sdp/v3"
	pion "github.com/pion/webrtc/v4"
)

// Local is opt-in. Neither the configured addresses nor credentials come from
// an API-provided URL. The caller supplies a renewable Google Home token, not SDM.
type Local struct {
	Profile  string `yaml:"profile"`
	Camera   string `yaml:"camera"`
	Bind     string `yaml:"bind"`
	DeviceID string `yaml:"device_id"`
	StreamID string `yaml:"stream_id"`
}

func (c Local) Dial(token func() (string, error)) (core.Producer, error) {
	bind, camera := net.ParseIP(c.Bind), net.ParseIP(c.Camera)
	if bind.To4() == nil || !bind.IsPrivate() || camera.To4() == nil || !camera.IsPrivate() ||
		bind.Equal(camera) || c.DeviceID == "" || c.StreamID == "" || token == nil {
		return nil, errors.New("nest: invalid local camera configuration")
	}
	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	f := &foyer{Local: c, token: token, http: client}
	return f.dial(bind, camera, 10*time.Second)
}

type localProducer struct {
	*webrtc.Conn
	session *foyer
	cancel  context.CancelFunc
	once    sync.Once
}

// Both profiles request direct media. A local-only source never switches to SDM.
func localPeer(bind, camera net.IP, modern bool) (*pion.PeerConnection, error) {
	var se pion.SettingEngine
	se.SetNetworkTypes([]pion.NetworkType{pion.NetworkTypeUDP4})
	se.SetIncludeLoopbackCandidate(bind.IsLoopback())
	se.SetIPFilter(bind.Equal)
	se.SetRemoteIPFilter(camera.Equal)

	var me pion.MediaEngine
	audio := pion.RTPCodecParameters{PayloadType: 111, RTPCodecCapability: pion.RTPCodecCapability{
		MimeType: pion.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1",
		RTCPFeedback: []pion.RTCPFeedback{{Type: "nack"}},
	}}
	if modern {
		audio.RTCPFeedback = append(audio.RTCPFeedback, pion.RTCPFeedback{Type: "transport-cc"})
		for _, kind := range []pion.RTPCodecType{pion.RTPCodecTypeAudio, pion.RTPCodecTypeVideo} {
			if err := me.RegisterHeaderExtension(pion.RTPHeaderExtensionCapability{URI: sdp.TransportCCURI}, kind); err != nil {
				return nil, err
			}
		}
		if err := me.RegisterHeaderExtension(pion.RTPHeaderExtensionCapability{URI: sdp.AudioLevelURI}, pion.RTPCodecTypeAudio); err != nil {
			return nil, err
		}
	}
	if err := me.RegisterCodec(audio, pion.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	type h264 struct {
		pt pion.PayloadType
		id string
	}
	profiles := []h264{{98, "42e01f"}}
	if modern {
		profiles = []h264{{102, "42e01f"}, {96, "640c1f"}}
	}
	fb := []pion.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}}
	if modern {
		fb = append(fb, pion.RTCPFeedback{Type: "transport-cc"})
	}
	fb = append(fb, pion.RTCPFeedback{Type: "ccm", Parameter: "fir"}, pion.RTCPFeedback{Type: "goog-remb"})
	for _, profile := range profiles {
		video := pion.RTPCodecParameters{PayloadType: profile.pt, RTPCodecCapability: pion.RTPCodecCapability{
			MimeType: pion.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=" + profile.id, RTCPFeedback: fb,
		}}
		rtx := pion.RTPCodecParameters{PayloadType: profile.pt + 1, RTPCodecCapability: pion.RTPCodecCapability{
			MimeType: pion.MimeTypeRTX, ClockRate: 90000, SDPFmtpLine: "apt=" + strconv.Itoa(int(profile.pt)),
		}}
		if modern {
			rtx.RTCPFeedback = fb
		}
		if err := me.RegisterCodec(video, pion.RTPCodecTypeVideo); err != nil {
			return nil, err
		}
		if err := me.RegisterCodec(rtx, pion.RTPCodecTypeVideo); err != nil {
			return nil, err
		}
	}
	api := pion.NewAPI(pion.WithSettingEngine(se), pion.WithMediaEngine(&me))
	return api.NewPeerConnection(pion.Configuration{BundlePolicy: pion.BundlePolicyMaxBundle})
}

func isDirect(pair *pion.ICECandidatePair, bind, camera net.IP) bool {
	return pair != nil && pair.Local != nil && pair.Remote != nil &&
		pair.Local.Typ == pion.ICECandidateTypeHost && pair.Remote.Typ == pion.ICECandidateTypeHost &&
		pair.Local.Protocol == pion.ICEProtocolUDP && pair.Remote.Protocol == pion.ICEProtocolUDP &&
		bind.Equal(net.ParseIP(pair.Local.Address)) && camera.Equal(net.ParseIP(pair.Remote.Address))
}

func (f foyer) dial(bind, camera net.IP, timeout time.Duration) (core.Producer, error) {
	switch f.Profile {
	case "legacy", "modern":
		return f.connect(bind, camera, timeout, f.Profile == "modern")
	case "", "auto":
		p, err := f.connect(bind, camera, timeout, false)
		// Never retry authorization, network, rate-limit or peer failures.
		if !errors.Is(err, errOfferRejected) || f.session != "" {
			return p, err
		}
		return f.connect(bind, camera, timeout, true)
	default:
		return nil, errors.New("nest: invalid local profile")
	}
}

func (f *foyer) connect(bind, camera net.IP, timeout time.Duration, modern bool) (core.Producer, error) {
	pc, err := localPeer(bind, camera, modern)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &localProducer{Conn: webrtc.NewConn(pc), session: f, cancel: cancel}
	p.Mode = core.ModeActiveProducer
	p.FormatName = "nest/lan"
	p.Protocol = "webrtc"
	ok := false
	defer func() {
		if !ok {
			_ = p.Stop()
		}
	}()

	offer, err := p.CreateCompleteOffer([]*core.Media{
		{Kind: core.KindAudio, Direction: core.DirectionSendRecv},
		{Kind: core.KindVideo, Direction: core.DirectionRecvonly},
		{Kind: "webrtc-datachannel"},
	})
	if err != nil {
		return nil, err
	}
	var answer string
	if modern {
		answer, err = f.openModern(ctx, offer)
	} else {
		answer, err = f.open(ctx, offer)
	}
	if err != nil {
		return nil, err
	}
	answer, err = localAnswer(answer, camera)
	if err != nil {
		return nil, err
	}
	// OnTrack can fire as soon as the remote description is applied.
	// Prepare receive-only tracks first. This source has no microphone.
	var desc sdp.SessionDescription
	if desc.Unmarshal([]byte(answer)) != nil {
		return nil, errors.New("nest: malformed session description")
	}
	// A camera may negotiate several H264 formats but send only one.
	// Publish the receiver for the payload type that actually arrived.
	tracks := make(map[uint8]*core.Receiver)
	for _, media := range webrtc.UnmarshalMedias(desc.MediaDescriptions) {
		if media.Direction != core.DirectionRecvonly {
			continue
		}
		for _, codec := range media.Codecs {
			if codec.Name != core.CodecH264 && codec.Name != core.CodecOpus {
				continue
			}
			selected := *media
			selected.Codecs = []*core.Codec{codec}
			tracks[codec.PayloadType] = core.NewReceiver(&selected, codec)
		}
	}

	var video, audio atomic.Pointer[core.Receiver]
	pc.OnTrack(func(t *pion.TrackRemote, _ *pion.RTPReceiver) {
		r := tracks[uint8(t.PayloadType())]
		if r == nil {
			return
		}
		ready := &video
		if r.Codec.Name == core.CodecOpus {
			ready = &audio
		}
		defer p.Close()
		for {
			if err := t.SetReadDeadline(time.Now().Add(timeout)); err != nil {
				return
			}
			pkt, _, err := t.ReadRTP()
			if err != nil {
				return
			}
			if len(pkt.Payload) > 0 {
				r.Input(pkt)
				if ready != nil {
					ready.Store(r)
					ready = nil
				}
			}
		}
	})
	if err = pc.SetRemoteDescription(pion.SessionDescription{Type: pion.SDPTypeAnswer, SDP: answer}); err != nil {
		return nil, errors.New("nest: invalid local WebRTC answer")
	}

	// A local request, or even a LAN candidate, is not evidence of the path.
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	poll := time.NewTicker(50 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-deadline.C:
			return nil, errors.New("nest: local connection timed out")
		case <-poll.C:
			switch pc.ConnectionState() {
			case pion.PeerConnectionStateFailed, pion.PeerConnectionStateClosed:
				return nil, errors.New("nest: local connection failed")
			case pion.PeerConnectionStateConnected:
				ice := pc.SCTP().Transport().ICETransport()
				pair, e := ice.GetSelectedCandidatePair()
				if e != nil || !isDirect(pair, bind, camera) {
					return nil, errors.New("nest: peer is not the configured camera")
				}
				v, a := video.Load(), audio.Load()
				if v == nil || a == nil {
					continue
				}
				p.Medias = []*core.Media{v.Media, a.Media}
				p.Receivers = []*core.Receiver{v, a}
				ok = true
				go p.renew(ctx)
				return p, nil
			}
		}
	}
}

func (p *localProducer) renew(ctx context.Context) {
	tick := time.NewTicker(2 * time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := p.session.intent(ctx); err != nil {
				_ = p.Stop()
				return
			}
		}
	}
}

func (p *localProducer) Start() error {
	defer p.Stop()
	return p.Conn.Start()
}

func (p *localProducer) Stop() error {
	p.once.Do(func() {
		p.cancel()
		_ = p.Conn.Close()
		p.session.end()
	})
	return nil
}
