package rtsp

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/AlexxIT/go2rtc/pkg/xnet"
	"github.com/AlexxIT/go2rtc/pkg/xnet/websocket"
)

// maxRedirects is the number of 301/302 redirects followed in a row,
// the same limit as net/http uses
const maxRedirects = 10

func NewClient(uri string) *Conn {
	return &Conn{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "rtsp",
		},
		uri: uri,
	}
}

func (c *Conn) Dial() (err error) {
	// A new connection must negotiate its own transports.
	// Do not carry the previous session's PLAY acknowledgement over.
	c.setupChannels = nil
	c.playOK.Store(false)
	if c.URL, err = url.Parse(c.uri); err != nil {
		return
	}

	var conn net.Conn

	switch c.Transport {
	case "", "tcp", "udp":
		timeout := c.Timeout
		if timeout == 0 {
			timeout = core.ConnDialTimeout
		} else if timeout < 0 {
			timeout = 0
		}
		conn, err = xnet.Dial(c.URL, timeout)

		// The insecure scheme controls TLS verification, not the RTSP request URI.
		if err == nil && c.URL.Scheme == "rtspx" {
			c.URL.Scheme = "rtsps"
		}

		if c.Transport != "udp" {
			c.Protocol = "rtsp+tcp"
		} else {
			c.Protocol = "rtsp+udp"
		}
	default:
		// Axis cameras require the binary WebSocket subprotocol.
		// https://github.com/AlexxIT/go2rtc/issues/415
		dialer := websocket.Dialer{
			Header:  http.Header{"Sec-WebSocket-Protocol": {"binary"}},
			Timeout: time.Second * c.Timeout,
		}
		ws, err := dialer.Dial(c.Transport)
		if err != nil {
			return err
		}

		// RTSP and interleaved RTP use a continuous byte stream.
		conn = ws.BinaryStream()
		c.Protocol = "ws"
	}
	if err != nil {
		return
	}

	// remove UserInfo from URL
	c.auth = tcp.NewAuth(c.URL.User)
	c.URL.User = nil

	c.conn = conn
	c.reader = bufio.NewReaderSize(conn, core.BufferSize)
	c.session = ""
	c.sequence.Store(0)
	c.state.Store(StateConn)

	for _, conn := range c.udpConn {
		_ = conn.Close()
	}
	c.udpConn = nil
	c.udpAddr = nil

	c.Connection.RemoteAddr = conn.RemoteAddr().String()
	c.Connection.Transport = conn
	c.Connection.URL = c.uri

	return nil
}

// Do send WriteRequest and receive and process WriteResponse
func (c *Conn) Do(req *tcp.Request) (*tcp.Response, error) {
	if err := c.WriteRequest(req); err != nil {
		return nil, err
	}

	res, err := c.ReadResponse()
	if err != nil {
		return nil, err
	}

	c.Fire(res)

	switch res.StatusCode {
	case http.StatusOK:
		c.redirects = 0
		return res, nil

	case http.StatusMovedPermanently, http.StatusFound:
		if c.redirects >= maxRedirects {
			c.redirects = 0
			return nil, errors.New("rtsp: too many redirects")
		}
		c.redirects++

		rawURL := res.Header.Get("Location")

		var u *url.URL
		if u, err = url.Parse(rawURL); err != nil {
			return nil, err
		}

		if u.User == nil {
			origin, err := url.Parse(c.uri)
			if err != nil {
				return nil, err
			}

			// Restore credentials only for the same origin.
			if u.Host == origin.Host && strings.HasPrefix(u.Scheme, origin.Scheme) {
				u.User = c.auth.UserInfo()
			}
		}

		req.Header.Del("Authorization")

		c.uri = u.String() // so auth will be saved on reconnect

		_ = c.conn.Close()

		if err = c.Dial(); err != nil {
			return nil, err
		}

		req.URL = c.URL // because path was changed

		return c.Do(req)

	case http.StatusUnauthorized:
		switch c.auth.Method {
		case tcp.AuthNone:
			if c.auth.ReadNone(res) {
				return c.Do(req)
			}
			return nil, errors.New("user/pass not provided")
		case tcp.AuthUnknown:
			if c.auth.Read(res) {
				return c.Do(req)
			}
		default:
			return nil, errors.New("wrong user/pass")
		}
	}

	return res, fmt.Errorf("wrong response on %s", req.Method)
}

// responseTimeout is how long roundTrip waits for an answer. A camera answers
// in a few milliseconds, the slowest TEARDOWN answer measured was 241 ms.
const responseTimeout = time.Second

// roundTrip is Do for a playing session, where Handle reads the socket and
// passes the responses on. It does not follow a redirect or repeat the request
// with new credentials. It does not wait while Handle is not reading, because
// nobody receives the answer then. The caller holds stateMu.
func (c *Conn) roundTrip(req *tcp.Request) (*tcp.Response, error) {
	responses := c.responses
	for len(responses) > 0 {
		<-responses // answers to earlier requests, ex. keepalive
	}

	if err := c.WriteRequest(req); err != nil {
		return nil, err
	}
	if responses == nil {
		return nil, errors.New("rtsp: connection is not read")
	}

	timeout := time.NewTimer(responseTimeout)
	defer timeout.Stop()

	for {
		select {
		case res, ok := <-responses:
			switch {
			case !ok:
				return nil, errors.New("rtsp: connection closed")
			case res.Header.Get("CSeq") != req.Header["CSeq"][0]:
				continue // answer to a keepalive
			case res.StatusCode != http.StatusOK:
				return res, fmt.Errorf("wrong response on %s", req.Method)
			}
			return res, nil
		case <-timeout.C:
			return nil, fmt.Errorf("no response on %s", req.Method)
		}
	}
}

func (c *Conn) Options() error {
	req := &tcp.Request{Method: MethodOptions, URL: c.URL}

	res, err := c.Do(req)
	if err != nil {
		return err
	}

	if val := res.Header.Get("Content-Base"); val != "" {
		c.URL, err = urlParse(val)
		if err != nil {
			return err
		}
	}

	return nil
}

func (c *Conn) Describe() error {
	// 5.3 Back channel connection
	// https://www.onvif.org/specs/stream/ONVIF-Streaming-Spec.pdf
	req := &tcp.Request{
		Method: MethodDescribe,
		URL:    c.URL,
		Header: map[string][]string{
			"Accept": {"application/sdp"},
		},
	}

	if c.UserAgent != "" {
		// this camera will answer with 401 on DESCRIBE without User-Agent
		// https://github.com/AlexxIT/go2rtc/issues/235
		req.Header.Set("User-Agent", c.UserAgent)
	}

	res, err := c.Do(req)
	if err != nil {
		return err
	}

	if c.Keyframe == "" && res.Header.Get("Server") == unifiProtectServer {
		c.Keyframe = KeyframeReSETUP
	}

	if val := res.Header.Get("Content-Base"); val != "" {
		c.URL, err = urlParse(val)
		if err != nil {
			return err
		}
	}

	c.SDP = string(res.Body) // for info

	medias, err := UnmarshalSDP(res.Body)
	if err != nil {
		return err
	}

	if c.Media != "" {
		clone := make([]*core.Media, 0, len(medias))
		for _, media := range medias {
			if strings.Contains(c.Media, media.Kind) {
				clone = append(clone, media)
			}
		}
		medias = clone
	}

	// Only the camera speaker can receive transcoded audio. Keep the
	// camera's advertised codecs and leave incoming streams copy-only.
	for _, media := range medias {
		media.AllowTranscode = media.Kind == core.KindAudio && media.Direction == core.DirectionSendonly
	}

	// TODO: rewrite more smart
	if c.Medias == nil {
		c.Medias = medias
	} else if len(c.Medias) > len(medias) {
		c.Medias = c.Medias[:len(medias)]
	}

	c.mode = core.ModeActiveProducer

	return nil
}

func (c *Conn) Announce() (err error) {
	req := &tcp.Request{
		Method: MethodAnnounce,
		URL:    c.URL,
		Header: map[string][]string{
			"Content-Type": {"application/sdp"},
		},
	}

	req.Body, err = core.MarshalSDP(c.SessionName, c.Medias)
	if err != nil {
		return err
	}

	_, err = c.Do(req)
	return
}

func (c *Conn) Record() (err error) {
	req := &tcp.Request{
		Method: MethodRecord,
		URL:    c.URL,
		Header: map[string][]string{
			"Range": {"npt=0.000-"},
		},
	}

	_, err = c.Do(req)
	return
}

func (c *Conn) SetupMedia(media *core.Media) (byte, error) {
	channel, err := c.setupMedia(media)
	if err != nil {
		return 0, err
	}

	// The server may choose a different interleaved channel than requested.
	// Remember the actual transport only after a successful SETUP.
	if c.setupChannels == nil {
		c.setupChannels = make(map[*core.Media]byte)
	}
	c.setupChannels[media] = channel
	return channel, nil
}

func (c *Conn) setupMedia(media *core.Media) (byte, error) {
	rawURL := media.ID // control
	if !strings.Contains(rawURL, "://") {
		rawURL = c.URL.String()
		// prefix check for https://github.com/AlexxIT/go2rtc/issues/1236
		if !strings.HasSuffix(rawURL, "/") && !strings.HasPrefix(media.ID, "/") {
			rawURL += "/"
		}
		rawURL += media.ID
	}
	trackURL, err := urlParse(rawURL)
	if err != nil {
		return 0, err
	}

	var transport string
	var conn1, conn2 *net.UDPConn

	if c.Transport == "udp" {
		conn1, conn2, err = ListenUDPPair()
		if err != nil {
			return 0, err
		}

		port := conn1.LocalAddr().(*net.UDPAddr).Port
		transport = fmt.Sprintf("RTP/AVP;unicast;client_port=%d-%d", port, port+1)
	} else {
		// try to use media position as channel number
		for i, m := range c.Medias {
			if m.Equal(media) {
				transport = fmt.Sprintf(
					// i   - RTP (data channel)
					// i+1 - RTCP (control channel)
					"RTP/AVP/TCP;unicast;interleaved=%d-%d", i*2, i*2+1,
				)
				break
			}
		}
	}

	if transport == "" {
		return 0, fmt.Errorf("wrong media: %v", media)
	}

	req := &tcp.Request{
		Method: MethodSetup,
		URL:    trackURL,
		Header: map[string][]string{
			"Transport": {transport},
		},
	}

	var res *tcp.Response
	if c.state.Load() == StatePlay {
		// Handle reads the socket, ex. a backchannel added with #backchannel=noplay
		res, err = c.roundTrip(req)
	} else {
		res, err = c.Do(req)
	}
	if err != nil {
		if conn1 != nil {
			_ = conn1.Close()
			_ = conn2.Close()
		}

		// some Dahua/Amcrest cameras fail here because two simultaneous
		// backchannel connections
		if c.Backchannel && media.Direction != core.DirectionSendonly {
			c.Backchannel = false
			if err = c.Reconnect(); err != nil {
				return 0, err
			}
			return c.SetupMedia(media)
		}

		return 0, err
	}

	if c.session == "" {
		// Session: 7116520596809429228
		// Session: 216525287999;timeout=60
		if s := res.Header.Get("Session"); s != "" {
			if i := strings.IndexByte(s, ';'); i > 0 {
				c.session = s[:i]
				if i = strings.Index(s, "timeout="); i > 0 {
					c.keepalive, _ = strconv.Atoi(s[i+8:])
				}
			} else {
				c.session = s
			}
		}
	}

	// Parse server response
	transport = res.Header.Get("Transport")

	if c.Transport == "udp" {
		channel := byte(len(c.udpConn))
		var addr1, addr2 *net.UDPAddr

		// Dahua:   RTP/AVP/UDP;unicast;client_port=49292-49293;server_port=43670-43671;ssrc=7CB694B4
		// OpenIPC: RTP/AVP/UDP;unicast;client_port=59612-59613
		if s := core.Between(transport, "server_port=", ";"); s != "" {
			s1, s2, _ := strings.Cut(s, "-")
			port1 := core.Atoi(s1)
			port2 := core.Atoi(s2)
			// TODO: more smart handling empty server ports
			if port1 > 0 && port2 > 0 {
				remote := c.conn.RemoteAddr().(*net.TCPAddr)
				addr1 = &net.UDPAddr{IP: remote.IP, Port: port1, Zone: remote.Zone}
				addr2 = &net.UDPAddr{IP: remote.IP, Port: port2, Zone: remote.Zone}

				go func() {
					// Try to open a hole in the NAT router (to allow incoming UDP packets).
					// https://github.com/FFmpeg/FFmpeg/blob/aa91ae25b88e195e6af4248e0ab30605735ca1cd/libavformat/rtpdec.c#L416-L438
					_, _ = conn1.WriteToUDP([]byte{0x80, 0x00, 0x00, 0x00}, addr1)
					_, _ = conn2.WriteToUDP([]byte{0x80, 0xC8, 0x00, 0x01}, addr2)
				}()
			}
		}

		c.udpConn = append(c.udpConn, conn1, conn2)
		c.udpAddr = append(c.udpAddr, addr1, addr2)

		return channel, nil
	} else {
		// we send our `interleaved`, but camera can answer with another

		// Transport: RTP/AVP/TCP;unicast;interleaved=10-11;ssrc=10117CB7
		// Transport: RTP/AVP/TCP;unicast;destination=192.168.1.111;source=192.168.1.222;interleaved=0
		// Transport: RTP/AVP/TCP;ssrc=22345682;interleaved=0-1
		// Escam Q6 has a bug:
		// Transport: RTP/AVP;unicast;destination=192.168.1.111;source=192.168.1.222;interleaved=0-1
		s := core.Between(transport, "interleaved=", "-")
		i, err := strconv.Atoi(s)
		if err != nil {
			return 0, fmt.Errorf("wrong transport: %s", transport)
		}

		return byte(i), nil
	}
}

func (c *Conn) Play() (err error) {
	req := &tcp.Request{Method: MethodPlay, URL: c.URL}
	return c.WriteRequest(req)
}

func (c *Conn) Teardown() (err error) {
	// TEARDOWN ends the session even when the TCP connection stays open.
	c.setupChannels = nil
	// allow TEARDOWN from any state (ex. ANNOUNCE > SETUP)
	req := &tcp.Request{Method: MethodTeardown, URL: c.URL}
	return c.WriteRequest(req)
}

func (c *Conn) Close() error {
	if c.mode == core.ModeActiveProducer {
		_ = c.Teardown()
	}
	return c.closeConn()
}

func (c *Conn) closeConn() error {
	c.setupChannels = nil
	for _, conn := range c.udpConn {
		_ = conn.Close()
	}
	return c.conn.Close()
}

func (c *Conn) WriteToUDP(b []byte, channel byte) (int, error) {
	if !c.hasUDPPeer(channel) {
		return 0, fmt.Errorf("rtsp: no UDP peer for channel %d", channel)
	}
	return c.udpConn[channel].WriteToUDP(b, c.udpAddr[channel])
}

func (c *Conn) hasUDPPeer(channel byte) bool {
	return int(channel) < len(c.udpConn) && c.udpConn[channel] != nil &&
		int(channel) < len(c.udpAddr) && c.udpAddr[channel] != nil
}

const listenUDPAttemps = 10

var listenUDPMu sync.Mutex

func ListenUDPPair() (*net.UDPConn, *net.UDPConn, error) {
	listenUDPMu.Lock()
	defer listenUDPMu.Unlock()

	for i := 0; i < listenUDPAttemps; i++ {
		// Get a random even port from the OS
		ln1, err := net.ListenUDP("udp", &net.UDPAddr{IP: nil, Port: 0})
		if err != nil {
			continue
		}

		var port1 = ln1.LocalAddr().(*net.UDPAddr).Port
		var port2 int

		// 11. RTP over Network and Transport Protocols (https://www.ietf.org/rfc/rfc3550.txt)
		// For UDP and similar protocols,
		// RTP SHOULD use an even destination port number and the corresponding
		// RTCP stream SHOULD use the next higher (odd) destination port number
		if port1&1 > 0 {
			port2 = port1 - 1
		} else {
			port2 = port1 + 1
		}

		ln2, err := net.ListenUDP("udp", &net.UDPAddr{IP: nil, Port: port2})
		if err != nil {
			_ = ln1.Close()
			continue
		}

		if port1 < port2 {
			return ln1, ln2, nil
		} else {
			return ln2, ln1, nil
		}
	}

	return nil, nil, fmt.Errorf("can't open two UDP ports")
}
