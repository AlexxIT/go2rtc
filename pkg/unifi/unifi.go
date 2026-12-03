package unifi

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/creds"
	"github.com/AlexxIT/go2rtc/pkg/tcp"
	"github.com/pion/rtp"
)

const (
	// opusPayloadType matches RFC 7587 dynamic PT used by Protect / FFmpeg RTP output.
	opusPayloadType = 97
	opusClockRate   = 48000
	// Opus DTX (1 byte) and WebRTC muted-track digital silence (3 bytes, e.g. f8 ff fe)
	// are <= 3 bytes; real speech frames are larger.
	minOpusVoiceBytes = 4
	maxBodySize       = 1 << 20
)

type micPacket struct {
	trackID   uint32
	ssrc      uint32
	timestamp uint32
	payload   []byte
}

// Client streams microphone Opus RTP directly to a UniFi Protect camera's
// talkback session over UDP (pure Go, no FFmpeg).
type Client struct {
	core.Connection

	// OnSession is called (if non-nil) when a Protect talkback session opens.
	OnSession func(session *Session) `json:"-"`

	url      *url.URL
	cameraID string
	apiKey   string

	ctx    context.Context
	cancel context.CancelFunc

	packets chan micPacket
	sent    atomic.Int64

	mu sync.Mutex
}

func (c *Client) MarshalJSON() ([]byte, error) {
	c.mu.Lock()
	conn := c.Connection
	conn.Senders = append([]*core.Sender(nil), c.Senders...)
	c.mu.Unlock()
	conn.Send = int(c.sent.Load())
	return json.Marshal(&conn)
}

// clients - secure and insecure, without redirects, so X-API-KEY never goes to another host.
var clients = [2]*http.Client{newClient(false), newClient(true)}

func newClient(insecure bool) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: insecure}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// timeout - for each Protect API request.
var timeout = core.ConnDialTimeout

// retryDelay - minimum time of one failed talkback attempt.
var retryDelay = 5 * time.Second

// idleTimeout - close UDP socket after this much silence so the next talkburst
// refreshes POST /talkback-session cleanly.
var idleTimeout = 60 * time.Second

// switchTimeout - how long the active microphone must be silent before another
// connected microphone takes over the speaker.
var switchTimeout = 300 * time.Millisecond

type Session struct {
	URL          string `json:"url"`
	Codec        string `json:"codec"`
	SamplingRate int    `json:"samplingRate"`
}

func Dial(rawURL string) (*Client, error) {
	u, err := url.Parse(strings.TrimPrefix(rawURL, "unifi:"))
	if err != nil {
		return nil, err
	}

	switch u.Scheme {
	case "http", "https", "httpx":
	default:
		return nil, errors.New("unifi: unsupported scheme: " + u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("unifi: host required")
	}
	if u.User != nil {
		return nil, errors.New("unifi: userinfo not supported")
	}

	query := u.Query()
	cameraID, apiKey := query.Get("camera_id"), query.Get("api_key")
	if cameraID == "" || apiKey == "" {
		return nil, errors.New("unifi: camera_id and api_key required")
	}

	creds.AddSecret(apiKey)

	u.RawQuery = ""
	u.Fragment = ""

	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{
		Connection: core.Connection{
			ID:         core.NewID(),
			FormatName: "unifi",
			Protocol:   "http",
			RemoteAddr: u.Host,
			URL:        rawURL,
		},
		url:      u,
		cameraID: cameraID,
		apiKey:   apiKey,
		ctx:      ctx,
		cancel:   cancel,
		packets:  make(chan micPacket, 64),
	}

	var camera struct {
		FeatureFlags struct {
			HasSpeaker bool `json:"hasSpeaker"`
		} `json:"featureFlags"`
	}
	if err = c.request("GET", "", &camera); err != nil {
		cancel()
		return nil, err
	}

	if camera.FeatureFlags.HasSpeaker {
		c.Medias = []*core.Media{
			{
				Kind:      core.KindAudio,
				Direction: core.DirectionSendonly,
				Codecs: []*core.Codec{
					{Name: core.CodecOpus, ClockRate: opusClockRate, Channels: 2},
					{Name: core.CodecOpus, ClockRate: opusClockRate},
				},
			},
		}
	}

	return c, nil
}

func (c *Client) GetTrack(*core.Media, *core.Codec) (*core.Receiver, error) {
	return nil, core.ErrCantGetTrack
}

// AddTrack attaches a microphone track. The talkback session is only opened
// once real RTP audio arrives, so passive viewing never activates the speaker.
// All attached tracks remain connected; Start arbitrates between concurrent
// speakers so disconnecting one client never drops another active caller.
func (c *Client) AddTrack(media *core.Media, _ *core.Codec, track *core.Receiver) error {
	c.mu.Lock()
	if c.ctx.Err() != nil {
		c.mu.Unlock()
		return c.ctx.Err()
	}

	trackID := core.NewID()
	sender := core.NewSender(media, track.Codec)
	sender.Handler = func(packet *rtp.Packet) {
		if len(packet.Payload) < minOpusVoiceBytes {
			return
		}
		payload := make([]byte, len(packet.Payload))
		copy(payload, packet.Payload)
		select {
		case c.packets <- micPacket{
			trackID:   trackID,
			ssrc:      packet.SSRC,
			timestamp: packet.Timestamp,
			payload:   payload,
		}:
		default:
		}
	}
	sender.HandleRTP(track)
	c.Senders = append(c.Senders, sender)
	c.mu.Unlock()
	return nil
}

func (c *Client) Start() error {
	ssrc := rand.Uint32()
	seq := uint16(rand.Uint32())
	buf := make([]byte, 1500)

	for {
		var first micPacket
		select {
		case first = <-c.packets:
		case <-c.ctx.Done():
			return nil
		}

		ts := time.Now()
		addr, err := c.openSession()
		if err != nil {
			c.waitRetry(ts)
			return err
		}

		udpAddr, err := net.ResolveUDPAddr("udp", addr)
		if err != nil {
			c.waitRetry(ts)
			return err
		}

		// Use an unconnected UDP socket so transient ICMP port-unreachable
		// errors (e.g. camera still opening its talkback port) don't abort streaming.
		network := "udp4"
		if udpAddr.IP.To4() == nil {
			network = "udp6"
		}
		conn, err := net.ListenPacket(network, "")
		if err != nil {
			c.waitRetry(ts)
			return err
		}

		// Drop stale packets queued while POST /talkback-session was in flight
		// so the camera receives live audio rather than a burst of old frames.
	drain:
		for {
			select {
			case next := <-c.packets:
				first = next
			default:
				break drain
			}
		}

		err = c.forward(conn, udpAddr, first, ssrc, &seq, &buf)
		_ = conn.Close()
		if err != nil {
			c.waitRetry(ts)
			return err
		}
		if c.ctx.Err() != nil {
			return nil
		}
	}
}

func (c *Client) forward(conn net.PacketConn, dst *net.UDPAddr, first micPacket, ssrc uint32, seq *uint16, buf *[]byte) error {
	var (
		activeTrack uint32
		outTS       uint32
		lastInTS    uint32
		lastSSRC    uint32
		lastTime    time.Time
		hasPrev     bool
	)

	writePacket := func(pkt micPacket) (bool, error) {
		now := time.Now()
		marker := false

		if !hasPrev {
			activeTrack = pkt.trackID
			outTS = pkt.timestamp
			marker = true
			hasPrev = true
		} else {
			gap := now.Sub(lastTime)
			if pkt.trackID != activeTrack {
				// Stick with the current speaker until silent for switchTimeout.
				if gap < switchTimeout {
					return false, nil
				}
				activeTrack = pkt.trackID
				step := uint32(gap * opusClockRate / time.Second)
				if step < 960 {
					step = 960
				}
				outTS += step
				marker = true
			} else if pkt.ssrc == lastSSRC && gap < 5*time.Second {
				delta := int32(pkt.timestamp - lastInTS)
				if delta <= 0 {
					// Drop duplicate or reordered packet without advancing timestamps.
					return false, nil
				}
				if delta < opusClockRate*5 {
					outTS += uint32(delta)
					if gap > 100*time.Millisecond {
						marker = true
					}
				} else {
					step := uint32(gap * opusClockRate / time.Second)
					if step < 960 {
						step = 960
					}
					outTS += step
					marker = true
				}
			} else {
				step := uint32(gap * opusClockRate / time.Second)
				if step < 960 {
					step = 960
				}
				outTS += step
				marker = true
			}
		}

		lastInTS = pkt.timestamp
		lastSSRC = pkt.ssrc
		lastTime = now

		need := 12 + len(pkt.payload)
		if len(*buf) < need {
			*buf = make([]byte, need)
		}
		b := (*buf)[:need]
		b[0] = 0x80 // RFC 3550 V=2, P=0, X=0, CC=0 (strips WebRTC extensions)
		b[1] = opusPayloadType
		if marker {
			b[1] |= 0x80
		}
		binary.BigEndian.PutUint16(b[2:4], *seq)
		binary.BigEndian.PutUint32(b[4:8], outTS)
		binary.BigEndian.PutUint32(b[8:12], ssrc)
		copy(b[12:], pkt.payload)
		*seq++

		_ = conn.SetWriteDeadline(now.Add(core.ConnDeadline))
		n, err := conn.WriteTo(b, dst)
		if err != nil {
			return false, err
		}
		c.sent.Add(int64(n))
		return true, nil
	}

	if _, err := writePacket(first); err != nil {
		return err
	}

	idle := time.NewTimer(idleTimeout)
	defer idle.Stop()

	for {
		select {
		case pkt := <-c.packets:
			sent, err := writePacket(pkt)
			if err != nil {
				return err
			}
			if sent {
				if !idle.Stop() {
					select {
					case <-idle.C:
					default:
					}
				}
				idle.Reset(idleTimeout)
			}
		case <-idle.C:
			return nil
		case <-c.ctx.Done():
			return nil
		}
	}
}

func (c *Client) openSession() (string, error) {
	var session Session
	if err := c.request("POST", "/talkback-session", &session); err != nil {
		return "", err
	}
	if !strings.EqualFold(session.Codec, "opus") {
		return "", errors.New("unifi: unsupported talkback codec: " + session.Codec)
	}
	addr, err := TalkbackAddr(session.URL)
	if err != nil {
		return "", err
	}
	if c.OnSession != nil {
		c.OnSession(&session)
	}
	return addr, nil
}

func (c *Client) waitRetry(start time.Time) {
	d := retryDelay - time.Since(start)
	if d <= 0 {
		return
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-c.ctx.Done():
	}
}

func (c *Client) Stop() error {
	c.cancel()
	c.mu.Lock()
	err := c.Connection.Stop()
	c.Senders = nil
	c.mu.Unlock()
	return err
}

func (c *Client) request(method, path string, v any) error {
	ctx, cancel := context.WithTimeout(c.ctx, timeout)
	defer cancel()

	u := *c.url
	u.Path = "/proxy/protect/integration/v1/cameras/" + url.PathEscape(c.cameraID) + path

	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-KEY", c.apiKey)

	// same rule as tcp.Do: self-signed certificate is OK for an IP address
	client := clients[0]
	switch {
	case u.Scheme == "httpx":
		req.URL.Scheme = "https"
		client = clients[1]
	case u.Scheme == "https" && tcp.IsIP(u.Hostname()):
		client = clients[1]
	}

	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode/100 != 2 {
		return errors.New("unifi: " + method + " " + u.Path + ": " + res.Status)
	}

	return json.NewDecoder(io.LimitReader(res.Body, maxBodySize)).Decode(v)
}

// TalkbackAddr validates a Protect talkback RTP URL and returns host:port.
func TalkbackAddr(s string) (string, error) {
	if s == "" {
		return "", errors.New("unifi: talkback url required")
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "rtp" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return "", errors.New("unifi: unsupported talkback url")
	}

	host := u.Hostname()
	port, err := strconv.Atoi(u.Port())
	if err != nil || port <= 0 || port > 65535 || host == "" {
		return "", errors.New("unifi: unsupported talkback url")
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		return "", errors.New("unifi: unsupported talkback url")
	}

	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}
