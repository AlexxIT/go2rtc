package rtsp

import (
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestURLParse(t *testing.T) {
	// https://github.com/AlexxIT/WebRTC/issues/395
	base := "rtsp://::ffff:192.168.1.123/onvif/profile.1/"
	u, err := urlParse(base)
	if err != nil {
		t.Fatal(err)
	}
	if got := u.Host; got != "192.168.1.123" {
		t.Errorf("u.Host = %q, want %q", got, "192.168.1.123")
	}

	// https://github.com/AlexxIT/go2rtc/issues/208
	base = "rtsp://rtsp://turret2-cam.lan:554/stream1/"
	u, err = urlParse(base)
	if err != nil {
		t.Fatal(err)
	}
	if got := u.Host; got != "turret2-cam.lan:554" {
		t.Errorf("u.Host = %q, want %q", got, "turret2-cam.lan:554")
	}

	// https://github.com/AlexxIT/go2rtc/issues/1852
	base = "192.168.253.220:1935/"
	u, err = urlParse(base)
	if err != nil {
		t.Fatal(err)
	}
	if got := u.Host; got != "192.168.253.220:1935" {
		t.Errorf("u.Host = %q, want %q", got, "192.168.253.220:1935")
	}
}

func TestURLParseIPv6(t *testing.T) {
	tests := []struct{ raw, want string }{
		{"rtsp://user:pass@::ffff:192.168.1.123/live", "rtsp://user:pass@192.168.1.123/live"},
		{"rtsp://fd00::12/live", "rtsp://[fd00::12]/live"},
		{"rtsp://user:pass@fd00::12", "rtsp://user:pass@[fd00::12]"},
		{"rtsp://[fd00::12]:8554/live", "rtsp://[fd00::12]:8554/live"},
		{"rtsp://user:pass@192.168.1.123:554/a:b", "rtsp://user:pass@192.168.1.123:554/a:b"},
	}
	for _, tt := range tests {
		u, err := urlParse(tt.raw)
		if err != nil {
			t.Errorf("urlParse(%q): %v", tt.raw, err)
		} else if got := u.String(); got != tt.want {
			t.Errorf("urlParse(%q) = %q, want %q", tt.raw, got, tt.want)
		}
	}
}

func TestURLParseSlashInPassword(t *testing.T) {
	// part of the password must not become the host
	if u, err := urlParse("rtsp://user:pa/ss@192.168.1.123:554/live"); err == nil {
		t.Fatalf("host = %q, want error", u.Host)
	}
}

func TestUnmarshalSDPDuplicateSessionName(t *testing.T) {
	// https://github.com/AlexxIT/WebRTC/issues/417
	s := `v=0
o=- 91674849066 1 IN IP4 192.168.1.123
s=RtspServer
i=live
t=0 0
a=control:*
a=range:npt=0-
m=video 0 RTP/AVP 96
c=IN IP4 0.0.0.0
s=RtspServer
i=live
a=control:track0
a=range:npt=0-
a=rtpmap:96 H264/90000
a=fmtp:96 packetization-mode=1;profile-level-id=42001E;sprop-parameter-sets=Z0IAHvQCgC3I,aM48gA==
a=control:track0
m=audio 0 RTP/AVP 97
c=IN IP4 0.0.0.0
s=RtspServer
i=live
a=control:track1
a=range:npt=0-
a=rtpmap:97 MPEG4-GENERIC/8000/1
a=fmtp:97 profile-level-id=1;mode=AAC-hbr;sizelength=13;indexlength=3;indexdeltalength=3;config=1588
a=control:track1
`
	medias, err := UnmarshalSDP([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		kind, id, codec string
		rate            uint32
		payload         byte
	}{
		{core.KindVideo, "track0", core.CodecH264, 90000, 96},
		{core.KindAudio, "track1", core.CodecAAC, 8000, 97},
	}
	if len(medias) != len(want) {
		t.Fatalf("media count = %d, want %d", len(medias), len(want))
	}
	for i, w := range want {
		m := medias[i]
		if m == nil || len(m.Codecs) != 1 || m.Codecs[0] == nil {
			t.Fatalf("media %d: missing media or codec", i)
		}
		if m.Kind != w.kind || m.ID != w.id || m.Direction != core.DirectionRecvonly {
			t.Errorf("media %d: kind=%q id=%q direction=%q, want %q %q recvonly", i, m.Kind, m.ID, m.Direction, w.kind, w.id)
		}
		c := m.Codecs[0]
		if c.Name != w.codec || c.ClockRate != w.rate || c.PayloadType != w.payload {
			t.Errorf("media %d: codec=%q rate=%d payload=%d, want %q %d %d", i, c.Name, c.ClockRate, c.PayloadType, w.codec, w.rate, w.payload)
		}
	}
}

func TestUnmarshalSDPMisplacedFmtp(t *testing.T) {
	// https://github.com/AlexxIT/WebRTC/issues/419
	s := `v=0
o=- 1675628282 1675628283 IN IP4 192.168.1.123
s=streamed by the RTSP server
t=0 0
m=video 0 RTP/AVP 96
a=rtpmap:96 H264/90000
a=control:track0
m=audio 0 RTP/AVP 8
a=rtpmap:0 pcma/8000/1
a=control:track1
a=framerate:25
a=range:npt=now-
a=fmtp:96 packetization-mode=1;profile-level-id=64001F;sprop-parameter-sets=Z0IAH5WoFAFuQA==,aM48gA==
`
	medias, err := UnmarshalSDP([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	if len(medias) != 2 {
		t.Fatalf("media count = %d, want 2", len(medias))
	}
	if medias[0] == nil || len(medias[0].Codecs) != 1 || medias[0].Codecs[0] == nil {
		t.Fatal("missing video codec")
	}
	codec := medias[0].Codecs[0]
	if codec.Name != core.CodecH264 {
		t.Errorf("codec = %q, want H264", codec.Name)
	}
	const want = "packetization-mode=1;profile-level-id=64001F;sprop-parameter-sets=Z0IAH5WoFAFuQA==,aM48gA=="
	if codec.FmtpLine != want {
		t.Errorf("fmtp = %q, want %q", codec.FmtpLine, want)
	}
}

func TestUnmarshalSDPBackchannel(t *testing.T) {
	s := `v=0
o=- 1680614126554766 1 IN IP4 192.168.0.3
s=Session streamed by "preview"
t=0 0
a=tool:BC Streaming Media v202210012022.10.01
a=type:broadcast
a=control:*
a=range:npt=now-
a=x-qt-text-nam:Session streamed by "preview"
m=video 0 RTP/AVP 96
c=IN IP4 0.0.0.0
b=AS:8192
a=rtpmap:96 H264/90000
a=range:npt=now-
a=fmtp:96 packetization-mode=1;profile-level-id=640033;sprop-parameter-sets=Z2QAM6wVFKAoAPGQ,aO48sA==
a=recvonly
a=control:track1
m=audio 0 RTP/AVP 97
c=IN IP4 0.0.0.0
b=AS:8192
a=rtpmap:97 MPEG4-GENERIC/16000
a=fmtp:97 streamtype=5;profile-level-id=1;mode=AAC-hbr;sizelength=13;indexlength=3;indexdeltalength=3;config=1408;
a=recvonly
a=control:track2
m=audio 0 RTP/AVP 8
a=control:track3
a=rtpmap:8 PCMA/8000
a=sendonly`
	medias, err := UnmarshalSDP([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(medias); got != 3 {
		t.Fatalf("len(medias) = %v, want %v", got, 3)
	}
}

func TestUnmarshalSDPApplicationMedia(t *testing.T) {
	s := `v=0
o=- 14665860 31787219 1 IN IP4 10.0.0.94
s=Session streamed by "MERCURY RTSP Server"
t=0 0
m=video 0 RTP/AVP 96
c=IN IP4 0.0.0.0
b=AS:4096
a=range:npt=0-
a=control:track1
a=rtpmap:96 H264/90000
a=fmtp:96 packetization-mode=1; profile-level-id=640016; sprop-parameter-sets=Z2QAFqzGoCgPaEAAAAMAQAAAB6E=,aOqPLA==
m=audio 0 RTP/AVP 8
a=rtpmap:8 PCMA/8000
a=control:track2
m=application/MERCURY 0 RTP/AVP smart/1/90000
a=rtpmap:95 MERCURY/90000
a=control:track3
`
	medias, err := UnmarshalSDP([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(medias); got != 3 {
		t.Fatalf("len(medias) = %v, want %v", got, 3)
	}
}

func TestUnmarshalSDPMixedDirections(t *testing.T) {
	s := `v=0
o=CV-RTSPHandler 1123412 0 IN IP4 192.168.1.22
s=Camera
c=IN IP4 192.168.1.22
t=0 0
a=charset:Shift_JIS
a=range:npt=0-
a=control:*
a=etag:1234567890
m=video 0 RTP/AVP 99
a=rtpmap:99 H264/90000
a=fmtp:99 profile-level-id=42A01E;packetization-mode=1;sprop-parameter-sets=Z0KgKedAPAET8uAIEAABd2AAK/IGAAADAC+vCAAAHc1lP//jAAADABfXhAAADuayn//wIA==,aN48gA==
a=control:trackID=1
a=sendonly
m=audio 0 RTP/AVP 127
a=rtpmap:127 mpeg4-generic/8000/1
a=fmtp:127 streamtype=5; profile-level-id=15; mode=AAC-hbr; sizeLength=13; indexLength=3; indexDeltalength=3; config=1588; CTSDeltaLength=0; DTSDeltaLength=0;
a=control:trackID=2
`
	medias, err := UnmarshalSDP([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(medias); got != 2 {
		t.Fatalf("len(medias) = %v, want %v", got, 2)
	}
	if got := medias[0].Direction; got != "recvonly" {
		t.Errorf("medias[0].Direction = %q, want %q", got, "recvonly")
	}
	if got := medias[1].Direction; got != "recvonly" {
		t.Errorf("medias[1].Direction = %q, want %q", got, "recvonly")
	}
}

func TestUnmarshalSDPONVIFMetadata(t *testing.T) {
	// https://github.com/AlexxIT/go2rtc/issues/1278
	s := `v=0
o=- 3730506281693 1 IN IP4 172.20.0.215
s=IP camera Live streaming
i=stream1
t=0 0
a=tool:LIVE555 Streaming Media v2014.02.04
a=type:broadcast
a=control:*
a=range:npt=0-
a=x-qt-text-nam:IP camera Live streaming
a=x-qt-text-inf:stream1
m=video 0 RTP/AVP 26
c=IN IP4 172.20.0.215
b=AS:1500
a=x-bufferdelay:0.55000
a=x-dimensions:1280,960
a=control:track1
m=audio 0 RTP/AVP 0
c=IN IP4 172.20.0.215
b=AS:64
a=x-bufferdelay:0.55000
a=control:track2
m=application 0 RTP/AVP 107
c=IN IP4 172.20.0.215
b=AS:1
a=x-bufferdelay:0.55000
a=rtpmap:107 vnd.onvif.metadata/90000/500
a=control:track4
m=vana 0 RTP/AVP 108
c=IN IP4 172.20.0.215
b=AS:1
a=x-bufferdelay:0.55000
a=rtpmap:108 video.analysis/90000/500
a=control:track5
`
	medias, err := UnmarshalSDP([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(medias); got != 4 {
		t.Fatalf("len(medias) = %v, want %v", got, 4)
	}
}

func TestUnmarshalSDPIncompleteConnection(t *testing.T) {
	// https://github.com/AlexxIT/go2rtc/issues/1426
	s := `v=0
o=- 1001 1 IN
s=VCP IPC Realtime stream
m=video 0 RTP/AVP 105
c=IN
a=control:rtsp://1.0.1.113/media/video2/video
a=rtpmap:105 H264/90000
a=fmtp:105 profile-level-id=640016; packetization-mode=1; sprop-parameter-sets=Z2QAFqw7UFAX/LCAAAH0AABOIEI=,aOqPLA==
a=recvonly
m=audio 0 RTP/AVP 0
c=IN
a=fmtp:0 RTCP=0
a=control:rtsp://1.0.1.113/media/video2/audio1
a=recvonly
m=audio 0 RTP/AVP 0
c=IN
a=control:rtsp://1.0.1.113/media/video2/backchannel
a=rtpmap:0 PCMA/8000
a=rtpmap:0 PCMU/8000
a=sendonly
m=application 0 RTP/AVP 107
c=IN
a=control:rtsp://1.0.1.113/media/video2/metadata
a=rtpmap:107 vnd.onvif.metadata/90000
a=fmtp:107 DecoderTag=h3c-v3 RTCP=0
a=recvonly
`
	medias, err := UnmarshalSDP([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(medias); got != 4 {
		t.Fatalf("len(medias) = %v, want %v", got, 4)
	}
}

func TestHikvisionPCM(t *testing.T) {
	s := `v=0
o=- 1721969533379665 1721969533379665 IN IP4 192.168.1.12
s=Media Presentation
e=NONE
b=AS:5100
t=0 0
a=control:rtsp://192.168.1.12:554/Streaming/channels/101/
m=video 0 RTP/AVP 96
c=IN IP4 0.0.0.0
b=AS:5000
a=recvonly
a=x-dimensions:3200,1800
a=control:rtsp://192.168.1.12:554/Streaming/channels/101/trackID=1
a=rtpmap:96 H264/90000
a=fmtp:96 profile-level-id=420029; packetization-mode=1; sprop-parameter-sets=Z2QAM6wVFKAyAOP5f/AAEAAWyAAAH0AAB1MAIA==,aO48sA==
m=audio 0 RTP/AVP 11
c=IN IP4 0.0.0.0
b=AS:50
a=recvonly
a=control:rtsp://192.168.1.12:554/Streaming/channels/101/trackID=2
a=rtpmap:11 PCM/48000
a=Media_header:MEDIAINFO=494D4B4801030000040000010170011080BB0000007D000000000000000000000000000000000000;
a=appversion:1.0
`
	medias, err := UnmarshalSDP([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(medias); got != 2 {
		t.Fatalf("len(medias) = %v, want %v", got, 2)
	}
	if len(medias[1].Codecs) == 0 {
		t.Fatal("missing audio codec")
	}
	if got := medias[1].Codecs[0].Name; got != core.CodecPCML {
		t.Errorf("medias[1].Codecs[0].Name = %q, want %q", got, core.CodecPCML)
	}
}

func FuzzUnmarshalSDP(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte(sdpHeader + "\nm=video 0 RTP/AVP 96\na=rtpmap:96 H264/90000\na=control:track0\n"))
	f.Add([]byte(sdpHeader + "\nm=audio 0 RTP/AVP 8\na=rtpmap:8 PCMA/8000\n"))
	f.Add([]byte(sdpHeader + "\nm=video 0 RTP/AVP 96\ns=duplicate\nc=invalid\na=rtpmap:96 H264/\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 16<<10 {
			return
		}
		medias, err := UnmarshalSDP(data)
		if err != nil {
			return
		}
		for _, media := range medias {
			if media == nil {
				t.Fatal("nil media")
			}
			for _, codec := range media.Codecs {
				if codec == nil {
					t.Fatal("nil codec")
				}
			}
		}
	})
}
