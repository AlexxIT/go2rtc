package webrtc

import (
	"errors"
	"fmt"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api/ws"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/webrtc"
	"github.com/AlexxIT/go2rtc/pkg/xnet/websocket"
	pion "github.com/pion/webrtc/v4"
)

// lakeReceiveWindow accepts repairs that arrive hundreds of packets late.
const lakeReceiveWindow = 4096

// lakeTimeout is longer than connectTimeout: a battery camera wakes up
// before the answer comes.
var lakeTimeout = 45 * time.Second

// lakeClient connects to a Wyze Lake (Agora) camera through the signaling
// shim of docker-wyze-bridge. The messages are those of go2rtcClient, but the
// websocket stays open as long as the producer: the shim keeps the Agora
// session for that time, and closes the websocket when the session ends.
// ex: ws://127.0.0.1:5080/internal/wyze/lake/camera1
func lakeClient(url string) (_ core.Producer, err error) {
	deadline := time.Now().Add(lakeTimeout)

	conn, err := websocket.Dial(url)
	if err != nil {
		return nil, fmt.Errorf("webrtc: lake: connect failed: %w", err)
	}

	defer func() {
		if err != nil {
			_ = conn.Close()
		}
	}()

	pc, err := lakePeerConnection()
	if err != nil {
		return nil, err
	}

	defer func() {
		if err != nil {
			_ = pc.Close()
		}
	}()

	var connState core.Waiter

	prod := webrtc.NewConn(pc)
	prod.FormatName = "webrtc/lake"
	prod.Mode = core.ModeActiveProducer
	prod.Protocol = "ws"
	prod.URL = url
	prod.Reorder = true
	prod.Keyframes = true
	prod.Listen(func(msg any) {
		if state, ok := msg.(pion.PeerConnectionState); ok {
			switch state {
			case pion.PeerConnectionStateConnecting:
			case pion.PeerConnectionStateConnected:
				connState.Done(nil)
			default:
				connState.Done(errors.New("webrtc: lake: connect failed: " + state.String()))
				_ = conn.Close()
			}
		}
	})

	medias := []*core.Media{
		{Kind: core.KindVideo, Direction: core.DirectionRecvonly},
		{Kind: core.KindAudio, Direction: core.DirectionRecvonly},
	}

	// The gateway is ICE-lite and takes no candidates from the client.
	offer, err := prod.CreateOffer(medias)
	if err != nil {
		return nil, err
	}

	_ = conn.SetDeadline(deadline)
	if err = conn.WriteJSON(&ws.Message{Type: "webrtc/offer", Value: offer}); err != nil {
		return nil, fmt.Errorf("webrtc: lake: connect failed: %w", err)
	}

	var answer ws.Message
	if err = conn.ReadJSON(&answer); err != nil {
		return nil, fmt.Errorf("webrtc: lake: connect failed: %w", err)
	}
	if answer.Type != "webrtc/answer" {
		return nil, errors.New("webrtc: lake: connect failed: " + answer.String())
	}
	_ = conn.SetDeadline(time.Time{})

	if err = prod.SetAnswer(answer.String()); err != nil {
		return nil, err
	}

	go func() {
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				connState.Done(fmt.Errorf("webrtc: lake: connect failed: %w", err))
				_ = prod.Close()
				return
			}
		}
	}()

	if err = waitConnected(&connState, deadline); err != nil {
		return nil, err
	}

	return prod, nil
}

func lakePeerConnection() (*pion.PeerConnection, error) {
	api, err := webrtc.NewReceiveAPI(lakeReceiveWindow)
	if err != nil {
		return nil, err
	}
	return api.NewPeerConnection(pion.Configuration{})
}
