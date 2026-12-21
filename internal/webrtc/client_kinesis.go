package webrtc

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/webrtc"
	"github.com/AlexxIT/go2rtc/pkg/xnet/websocket"
	pion "github.com/pion/webrtc/v4"
)

type kinesisRequest struct {
	Action   string `json:"action"`
	ClientID string `json:"recipientClientId"`
	Payload  []byte `json:"messagePayload"`
}

func (k kinesisRequest) String() string {
	return fmt.Sprintf("action=%s, payload=%s", k.Action, k.Payload)
}

type kinesisResponse struct {
	Payload []byte `json:"messagePayload"`
	Type    string `json:"messageType"`
}

func (k kinesisResponse) String() string {
	return fmt.Sprintf("type=%s, payload=%s", k.Type, k.Payload)
}

func kinesisClient(
	rawURL string, query url.Values, format string,
	sdpOffer func(prod *webrtc.Conn, query url.Values) (any, error),
) (core.Producer, error) {
	// 1. Connect to signalign server
	conn, err := websocket.Dial(rawURL)
	if err != nil {
		return nil, err
	}

	conn.MaxMessageBytes = 1 << 20

	// 2. Load ICEServers from query param (base64 json)
	conf := pion.Configuration{}

	if s := query.Get("ice_servers"); s != "" {
		conf.ICEServers, err = webrtc.UnmarshalICEServers([]byte(s))
		if err != nil {
			log.Warn().Err(err).Caller().Send()
		}
	}

	// close websocket when we ready return Producer or connection error
	defer conn.Close()

	// 3. Create Peer Connection
	api, err := webrtc.NewAPI()
	if err != nil {
		return nil, err
	}

	pc, err := api.NewPeerConnection(conf)
	if err != nil {
		return nil, err
	}

	defer func() {
		if err != nil {
			_ = pc.Close()
		}
	}()

	// Wyze cameras select stream quality via a viewer-created data channel;
	// without the switch command the camera serves its lowest profile.
	if profile := query.Get("profile"); profile != "" {
		dc, dcErr := pc.CreateDataChannel("My Data", nil)
		if dcErr != nil {
			log.Warn().Err(dcErr).Caller().Send()
		} else {
			dc.OnMessage(func(m pion.DataChannelMessage) {
				log.Debug().Msgf("[webrtc] wyze dc recv: %s", m.Data)
			})
			// OnDial instead of OnOpen: OnOpen fires only after the remote's
			// DATA_CHANNEL_ACK, which the Amazon KVS WebRTC C SDK on these
			// cameras never sends (its DCEP handler consumes OPEN without
			// replying). OnDial fires once OPEN is sent, and RFC 8832 allows
			// sending data without waiting for the ACK.
			dc.OnDial(func() {
				var dcID uint16
				if dc.ID() != nil {
					dcID = *dc.ID()
				}
				log.Debug().Msgf("[webrtc] wyze dc dialed, requesting profile=%s", profile)
				msg := fmt.Sprintf(
					`{"function":"switch","version":1,"payload":{"profile":%q},"interface":"resolution","resource_id":%d}`,
					profile, dcID,
				)
				if err := dc.SendText(msg); err != nil {
					log.Warn().Err(err).Caller().Send()
				}
			})
		}
	}

	// protect from sending ICE candidate before Offer
	var sendOffer core.Waiter

	// protect from blocking on errors
	defer sendOffer.Done(nil)

	// waiter will wait PC error or WS error or nil (connection OK)
	var connState core.Waiter

	req := kinesisRequest{
		ClientID: query.Get("client_id"),
	}

	prod := webrtc.NewConn(pc)
	prod.FormatName = format
	prod.Mode = core.ModeActiveProducer
	prod.Protocol = "ws"
	prod.URL = rawURL
	prod.Listen(func(msg any) {
		switch msg := msg.(type) {
		case *pion.ICECandidate:
			_ = sendOffer.Wait()

			cand := req
			cand.Action = "ICE_CANDIDATE"
			cand.Payload, _ = json.Marshal(msg.ToJSON())
			if err := conn.WriteJSON(&cand); err != nil {
				connState.Done(err)
				return
			}

			log.Trace().Msgf("[webrtc] kinesis send: %s", cand)

		case pion.PeerConnectionState:
			switch msg {
			case pion.PeerConnectionStateConnecting:
			case pion.PeerConnectionStateConnected:
				connState.Done(nil)
			default:
				connState.Done(errors.New("webrtc: " + msg.String()))
			}
		}
	})

	var payload any

	if sdpOffer == nil {
		medias := []*core.Media{
			{Kind: core.KindVideo, Direction: core.DirectionRecvonly},
			{Kind: core.KindAudio, Direction: core.DirectionRecvonly},
		}

		// 4. Create offer
		var offer string
		if offer, err = prod.CreateOffer(medias); err != nil {
			return nil, err
		}

		// 5. Send offer
		payload = pion.SessionDescription{
			Type: pion.SDPTypeOffer,
			SDP:  offer,
		}
	} else {
		if payload, err = sdpOffer(prod, query); err != nil {
			return nil, err
		}
	}

	req.Action = "SDP_OFFER"
	req.Payload, _ = json.Marshal(payload)
	if err = conn.WriteJSON(req); err != nil {
		return nil, err
	}

	log.Trace().Msgf("[webrtc] kinesis send: %s", req)

	sendOffer.Done(nil)

	go func() {
		var err error

		// will be closed when conn will be closed
		for {
			var data []byte
			if _, data, err = conn.ReadMessage(); err != nil {
				break
			}

			// Amazon KVS signaling sends empty text frames.
			if len(data) == 0 {
				continue
			}

			var res kinesisResponse
			if err = json.Unmarshal(data, &res); err != nil {
				break
			}

			log.Trace().Msgf("[webrtc] kinesis recv: %s", res)

			switch res.Type {
			case "SDP_ANSWER":
				// 6. Get answer
				var sd pion.SessionDescription
				if err = json.Unmarshal(res.Payload, &sd); err != nil {
					break
				}

				if err = prod.SetAnswer(sd.SDP); err != nil {
					break
				}

			case "ICE_CANDIDATE":
				// 7. Continue to receiving candidates
				var ci pion.ICECandidateInit
				if err = json.Unmarshal(res.Payload, &ci); err != nil {
					break
				}

				if err = prod.AddCandidate(ci.Candidate); err != nil {
					break
				}
			}
		}

		connState.Done(err)
	}()

	// A camera that is offline can keep its signaling channel open and
	// never send an answer. The PC then stays in "new" with no deadline.
	// After a timeout, the deferred closes end the wait goroutine.
	waitErr := make(chan error, 1)
	go func() { waitErr <- connState.Wait() }()
	select {
	case err = <-waitErr:
	case <-time.After(kinesisConnectTimeout):
		err = errKinesisTimeout
	}
	if err != nil {
		return nil, err
	}

	return prod, nil
}

var kinesisConnectTimeout = 20 * time.Second

var errKinesisTimeout = errors.New("webrtc: kinesis: no connection before the timeout")

type wyzeKVS struct {
	ClientId string          `json:"ClientId"`
	Cam      string          `json:"cam"`
	Result   string          `json:"result"`
	Servers  json.RawMessage `json:"servers"`
	URL      string          `json:"signalingUrl"`
}

func wyzeClient(rawURL string, query url.Values) (core.Producer, error) {
	client := http.Client{Timeout: 5 * time.Second}
	res, err := client.Get(rawURL)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	b, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}

	var kvs wyzeKVS
	if err = json.Unmarshal(b, &kvs); err != nil {
		return nil, err
	}

	if kvs.Result != "ok" {
		return nil, errors.New("wyse: wrong result: " + kvs.Result)
	}

	params := url.Values{
		"client_id":   []string{kvs.ClientId},
		"ice_servers": []string{string(kvs.Servers)},
	}

	// forward stream-URL fragment params (e.g. #profile=2k) to the
	// kinesis client for the data-channel quality switch
	if profile := query.Get("profile"); profile != "" {
		params.Set("profile", profile)
	}

	return kinesisClient(kvs.URL, params, "webrtc/wyze", nil)
}
