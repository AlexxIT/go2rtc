package reolink

import (
	"context"
	"encoding/binary"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/baichuan"
)

func TestTalkSocketTransportFailure(t *testing.T) {
	const ability = `<body><TalkAbility version="1.1"><duplexList><duplex>fullDuplex</duplex></duplexList><audioStreamModeList><audioStreamMode>speaker</audioStreamMode></audioStreamModeList><audioConfigList><audioConfig><audioType>adpcm</audioType><sampleRate>16000</sampleRate><samplePrecision>16</samplePrecision><lengthPerEncoder>1016</lengthPerEncoder><soundTrack>mono</soundTrack></audioConfig></audioConfigList></TalkAbility></body>`
	for _, tc := range []struct {
		name, options string
		refuseLogin   bool
		loginAttempts int32
	}{
		{name: "dedicated_by_default", loginAttempts: 3},
		{name: "opt_out", options: "&options=talksocket:false", loginAttempts: 1},
		{name: "login_refused", refuseLogin: true, loginAttempts: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			type previewStart struct {
				conn    net.Conn
				request [20]byte
			}
			previews := make(chan previewStart, 1)
			reset := make(chan net.Conn, 1)
			var attempts atomic.Int32
			listener, _ := listenSharedTCPFixture(t, func(conn net.Conn, req [20]byte, command uint32) (bool, error) {
				switch command {
				case 1:
					if binary.LittleEndian.Uint16(req[18:]) != 0x6514 && attempts.Add(1) == 2 && tc.refuseLogin {
						return true, writeSharedTCPFixture(conn, req, command, loginRefusedStatus, nil)
					}
				case 3:
					previews <- previewStart{conn, req}
				case 10:
					return true, writeSharedTCPFixture(conn, req, command, 200, []byte(ability))
				case 11, 201:
					return true, writeSharedTCPFixture(conn, req, command, 200, nil)
				case 202:
					if err := conn.(*net.TCPConn).SetLinger(0); err != nil {
						return true, err
					}
					err := conn.Close()
					reset <- conn
					return true, err
				}
				return false, nil
			})
			registry := testRegistry(nil)
			s, err := parseURL("reolink://viewer:fixture@" + listener.Addr().String() + "/main?channel=2" + tc.options)
			requireNoError(t, err)
			producer := registry.acquire(registry.cameraKey(s), s)
			t.Cleanup(producer.cancel)
			input, err := openBaichuan(ctx, producer.camera, s)
			requireNoError(t, err)
			t.Cleanup(func() { _ = input.Close() })
			producer.input, producer.state = input, profileActive
			_, err = input.Read(ctx)
			requireNoError(t, err)
			preview := <-previews

			talk, err := producer.startTalk(ctx)
			requireNoError(t, err)
			if own, ok := talk.(*dedicatedTalk); ok {
				requireNoError(t, talk.Close(ctx))
				select {
				case <-own.client.TransportClosed():
				default:
					t.Fatal("stopping talk left its connection open")
				}
				talk, err = producer.startTalk(ctx)
				requireNoError(t, err)
			}
			t.Cleanup(func() { _ = talk.Close(ctx) })
			// The first write can succeed locally before the peer resets the socket.
			_ = talk.WriteBlock(ctx, make([]byte, talk.Format().BytesPerBlock()))
			select {
			case conn := <-reset:
				if wantDedicated := tc.loginAttempts == 3; (conn != preview.conn) != wantDedicated {
					t.Fatal("talk used the wrong connection")
				}
			case <-ctx.Done():
				t.Fatal("camera did not receive talk data")
			}
			if got := attempts.Load(); got != tc.loginAttempts {
				t.Fatalf("login attempts = %d, want %d", got, tc.loginAttempts)
			}
			if tc.loginAttempts == 3 {
				requireNoError(t, writeSharedTCPFixture(preview.conn, preview.request, 3, 200, sharedTCPFixtureVideo(42)))
				packet, err := input.Read(ctx)
				requireNoError(t, err)
				if packet.Kind != baichuan.MediaVideoP || len(packet.Data) != 8 || packet.Data[7] != 42 {
					t.Fatal("preview did not receive fresh video after talk reset")
				}
			} else if _, err := input.Read(ctx); err == nil || ctx.Err() != nil {
				t.Fatalf("shared preview did not report its transport failure: %v", err)
			}
		})
	}
}
