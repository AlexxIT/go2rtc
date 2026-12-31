package rtsp

import (
	"net"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/rtsp"
	"go.yaml.in/yaml/v3"
)

func TestResolveStreamName(t *testing.T) {
	rules := []route{
		{Path: "/cam/realmonitor", Query: map[string]string{"channel": "1", "subtype": "0"}, Stream: "front"},
		{Path: "/cam/realmonitor", Query: map[string]string{"channel": "1", "subtype": "1"}, Stream: "front_sub"},
		{Path: "/cam/realmonitor", Query: map[string]string{"channel": "2"}, Stream: "back"},
		{Path: "/empty", Query: map[string]string{"value": ""}, Stream: "explicit_empty"},
		{Path: "/encoded/path", Query: map[string]string{"label": "front door"}, Stream: "encoded"},
		{Path: "/alias", Stream: "first"},
		{Path: "/alias", Stream: "second"},
		{Path: "/invalid", Stream: ""},
	}
	for _, tt := range []struct{ query, want string }{
		{"/cam/realmonitor?channel=1&subtype=0", "front"},
		{"/cam/realmonitor?channel=1&subtype=1", "front_sub"},
		{"/cam/realmonitor?subtype=1&channel=1&unicast=true&proto=Onvif", "front_sub"},
		{"/cam/realmonitor?channel=%31&subtype=0", "front"},
		{"/cam/realmonitor?channel=2&subtype=1", "back"},
		{"/cam/realmonitor?channel=3&subtype=0", "cam/realmonitor"},
		{"/cam/realmonitor?channel=1", "cam/realmonitor"},
		{"/cam/realmonitor?channel=1&channel=2&subtype=0", "cam/realmonitor"},
		{"/cam/realmonitor?channel=1&channel=1&subtype=0", "cam/realmonitor"},
		{"/cam/realmonitor?channel=1&subtype=0&broken=%ZZ", "cam/realmonitor"},
		{"/cam/realmonitor?channel=1;subtype=0", "cam/realmonitor"},
		{"/cam/realmonitor/extra?channel=1&subtype=0", "cam/realmonitor/extra"},
		{"/camera?channel=1&subtype=0", "camera"},
		{"/camera?video=h264&audio=aac", "camera"},
		{"/empty", "empty"},
		{"/empty?value=", "explicit_empty"},
		{"/encoded%2Fpath?label=front+door", "encoded"},
		{"/alias", "first"},
		{"/invalid", "invalid"},
	} {
		t.Run(tt.query, func(t *testing.T) {
			// ParseQuery errors are deliberately handled by the resolver.
			u := &url.URL{}
			path, query, _ := strings.Cut(tt.query, "?")
			u.Path, _ = url.PathUnescape(path)
			u.RawQuery = query
			if got := resolveStreamName(u, rules); got != tt.want {
				t.Fatalf("stream = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestResolveStreamNameWithoutRoutes(t *testing.T) {
	u, _ := url.Parse("rtsp://localhost/nested%2Fcamera?channel=1&video=h264")
	if got := resolveStreamName(u, nil); got != "nested/camera" {
		t.Fatalf("stream = %q", got)
	}
}

func TestRoutesConfig(t *testing.T) {
	var conf struct {
		RTSP struct {
			Routes []route `yaml:"routes"`
		} `yaml:"rtsp"`
	}
	err := yaml.Unmarshal([]byte(`rtsp:
  routes:
    - path: /cam/realmonitor
      query:
        channel: "1"
        subtype: "1"
      stream: ingresso_sub
`), &conf)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse("rtsp://localhost/cam/realmonitor?channel=1&subtype=1")
	if got := resolveStreamName(u, conf.RTSP.Routes); got != "ingresso_sub" {
		t.Fatalf("stream = %q", got)
	}
}

type routeTestProducer struct {
	core.Connection
	done chan struct{}
	once sync.Once
}

func (p *routeTestProducer) Start() error {
	<-p.done
	return nil
}

func (p *routeTestProducer) Stop() error {
	p.once.Do(func() { close(p.done) })
	return p.Connection.Stop()
}

// Exercise the real RTSP dispatch and SDP response using local, silent tracks.
// No cameras, FFmpeg or system ports are needed.
func TestRTSPDescribeRoutes(t *testing.T) {
	oldRoutes, oldMedias := routes, defaultMedias
	t.Cleanup(func() { routes, defaultMedias = oldRoutes, oldMedias })
	defaultMedias = ParseQuery(url.Values{"audio": {""}})

	for _, item := range []struct{ name, codec string }{
		{"route_front", core.CodecPCMU}, {"route_back", core.CodecPCMA},
		{"route_normal", core.CodecPCMU}, {"cam/realmonitor", core.CodecPCMA},
	} {
		s, err := streams.New(item.name)
		if err != nil {
			t.Fatal(err)
		}
		p := &routeTestProducer{done: make(chan struct{})}
		p.Medias = []*core.Media{{Kind: core.KindAudio, Direction: core.DirectionRecvonly,
			Codecs: []*core.Codec{{Name: item.codec, ClockRate: 8000}}}}
		s.AddProducer(p)
		t.Cleanup(func() { _ = p.Stop(); streams.Delete(item.name) })
	}
	routes = []route{
		{Path: "/cam/realmonitor", Query: map[string]string{"channel": "1"}, Stream: "route_front"},
		{Path: "/cam/realmonitor", Query: map[string]string{"channel": "2"}, Stream: "route_back"},
		{Path: "/cam/realmonitor", Query: map[string]string{"channel": "3"}, Stream: "does_not_exist"},
	}
	for _, tt := range []struct {
		path, codec string
		auth        string
	}{
		{"/cam/realmonitor?channel=1&subtype=1&unicast=true&proto=Onvif", core.CodecPCMU, ""},
		{"/cam/realmonitor?channel=2", core.CodecPCMA, ""},
		{"/cam/realmonitor?channel=2&audio=pcmu", "", ""},
		{"/cam/realmonitor?channel=3", "", ""},
		{"/cam/realmonitor?channel=4", core.CodecPCMA, ""},
		{"/route_normal?channel=2", core.CodecPCMU, ""},
		{"/cam/realmonitor?channel=1", core.CodecPCMU, "valid"},
		{"/cam/realmonitor?channel=1", "", "invalid"},
	} {
		t.Run(tt.path, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				raw, err := ln.Accept()
				if err != nil {
					return
				}
				_ = raw.SetDeadline(time.Now().Add(5 * time.Second))
				server := rtsp.NewServer(raw)
				if tt.auth != "" {
					server.Auth("test", "route-password")
				}
				tcpHandler(server)
			}()
			authority := ln.Addr().String()
			if tt.auth != "" {
				password := "route-password"
				if tt.auth == "invalid" {
					password = "wrong-password"
				}
				authority = "test:" + password + "@" + authority
			}
			client := rtsp.NewClient("rtsp://" + authority + tt.path)
			if err := client.Dial(); err != nil {
				t.Fatal(err)
			}
			err = client.Describe()
			_ = client.Close()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("RTSP handler did not exit")
			}
			if tt.codec == "" {
				if err == nil {
					t.Fatal("unexpectedly described an unavailable stream or codec")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := client.Medias[0].Codecs[0].Name; got != tt.codec {
				t.Fatalf("codec = %q, want %q", got, tt.codec)
			}
		})
	}
}

func TestRTSPAnnounceIgnoresRoutes(t *testing.T) {
	oldRoutes := routes
	routes = []route{{Path: "/route_publish", Query: map[string]string{"channel": "1"}, Stream: "route_other"}}
	t.Cleanup(func() { routes = oldRoutes })
	s, err := streams.New("route_publish")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { streams.Delete("route_publish") })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		_ = raw.SetDeadline(time.Now().Add(5 * time.Second))
		tcpHandler(rtsp.NewServer(raw))
	}()
	client := rtsp.NewClient("rtsp://" + ln.Addr().String() + "/route_publish?channel=1")
	if err := client.Dial(); err != nil {
		t.Fatal(err)
	}
	client.Medias = []*core.Media{{Kind: core.KindVideo, Direction: core.DirectionSendonly,
		Codecs: []*core.Codec{{Name: core.CodecH264, ClockRate: 90000}}}}
	err = client.Announce()
	if err == nil && len(s.Sources()) != 1 {
		t.Error("publisher was not attached to the original path")
	}
	_ = client.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RTSP publisher handler did not exit")
	}
	if err != nil {
		t.Fatal(err)
	}
}
