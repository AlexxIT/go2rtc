package homekit

import (
	"net"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/srtp"
	"github.com/pion/rtcp"
	psrtp "github.com/pion/srtp/v3"
)

func TestRequestKeyframe(t *testing.T) {
	for _, keyframe := range []string{KeyframePLI, KeyframeFIR} {
		t.Run(keyframe, func(t *testing.T) {
			cam, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer cam.Close()

			key, salt := []byte("0123456789abcdef"), []byte("0123456789abcd")
			session := &srtp.Session{
				Local: &srtp.Endpoint{Addr: "127.0.0.1", MasterKey: key, MasterSalt: salt, SSRC: 11},
				Remote: &srtp.Endpoint{
					Addr: "127.0.0.1", Port: uint16(cam.LocalAddr().(*net.UDPAddr).Port),
					MasterKey: key, MasterSalt: salt, SSRC: 22,
				},
			}

			server := srtp.NewServer("127.0.0.1:0")
			server.AddSession(session)
			defer server.DelSession(session)

			ctx, err := psrtp.CreateContext(key, salt, psrtp.ProtectionProfileAes128CmHmacSha1_80)
			if err != nil {
				t.Fatal(err)
			}

			c := &Client{Keyframe: keyframe, videoSession: session}
			c.requestKeyframe()
			c.requestKeyframe() // too early, must be skipped

			b := make([]byte, 1500)
			_ = cam.SetReadDeadline(time.Now().Add(5 * time.Second))
			n, _, err := cam.ReadFrom(b)
			if err != nil {
				t.Fatal(err)
			}
			if b, err = ctx.DecryptRTCP(nil, b[:n], nil); err != nil {
				t.Fatal(err)
			}
			packets, err := rtcp.Unmarshal(b)
			if err != nil {
				t.Fatal(err)
			}
			if len(packets) != 2 {
				t.Fatalf("want a report and a request, got %v", packets)
			}
			if _, ok := packets[0].(*rtcp.ReceiverReport); !ok {
				t.Errorf("want a report first, got %T", packets[0])
			}

			switch p := packets[1].(type) {
			case *rtcp.PictureLossIndication:
				if keyframe != KeyframePLI || p.MediaSSRC != 22 {
					t.Errorf("wrong request: %v", p)
				}
			case *rtcp.FullIntraRequest:
				if keyframe != KeyframeFIR || len(p.FIR) != 1 || p.FIR[0].SSRC != 22 {
					t.Errorf("wrong request: %v", p)
				}
			default:
				t.Errorf("wrong request: %T", p)
			}

			_ = cam.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			if _, _, err = cam.ReadFrom(make([]byte, 1500)); err == nil {
				t.Error("second request was not limited")
			}
		})
	}
}
